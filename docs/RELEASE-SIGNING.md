# Release signing (optional)

Synus releases can be signed with an offline ed25519 key. With signing switched on, a server
(synus-link) only installs an agent bundle or synus-link binary whose version and sha256 appear
in a release manifest signed by that key. Someone who takes over the hub, or its image registry,
cannot push a build that was not signed. Signing is **off by default**. With no public key on a
server, updates work exactly as before: the hub is trusted over HTTPS, and every download must
match the sha256 the hub announces.

## Pieces

| Piece | Where |
|---|---|
| Keygen, sign, verify tool (Go standard library only) | `scripts/release/sign_manifest.go` |
| Signing step (uses Go, or openssl 3 if Go is missing) | `scripts/release/sign_manifest.sh` |
| Signs automatically when `SYNUS_RELEASE_SIGNING_KEY` is set | `scripts/release/write_manifest.sh` |
| Node-side verification | `link/internal/update/signature.go`, called from `update.go` |

### Formats

- **Private key** (`release.key`): one line, base64 of the 32-byte ed25519 seed. A 64-byte
  ed25519 private key (seed followed by public key) also works.
- **Public key** (`release.pub`): `synus-release-ed25519 <base64 32-byte key>`. Lines starting
  with `#` are comments. A bare base64 key also works. You can list several keys, one per line,
  for rotation. A manifest is accepted if any listed key verifies it.
- **Signature** (`manifest.json.sig`): one line, base64 of the 64-byte ed25519 signature over
  the **exact bytes** of `manifest.json`. There is no canonicalisation. Changing even one byte
  of the manifest (whitespace, a `jq` edit) breaks the signature, so re-sign after any edit.

## Making a key (once, offline)

```sh
go run scripts/release/sign_manifest.go keygen -out ~/synus-release-key
# -> release.key (0600, keep offline / in a secret store), release.pub, and the ldflags line
```

Never commit `release.key`. No key is shipped with the repository.

## Signing a release

Set `SYNUS_RELEASE_SIGNING_KEY` during the release build to either the key text or the path of
`release.key`. `write_manifest.sh` then writes `manifest.json.sig` next to `manifest.json`. You
can also set `SYNUS_RELEASE_PUBLIC_KEY` (base64, or the path of `release.pub`). The build then
checks the new signature against it and fails if the wrong key was used.

```sh
SYNUS_RELEASE_SIGNING_KEY=~/synus-release-key/release.key \
SYNUS_RELEASE_PUBLIC_KEY=~/synus-release-key/release.pub \
  sh scripts/release/build_local.sh
# or, for an already written manifest:
SYNUS_RELEASE_SIGNING_KEY=... sh scripts/release/sign_manifest.sh dist/manifest.json
go run scripts/release/sign_manifest.go verify dist/manifest.json ~/synus-release-key/release.pub
```

If the key is not set, the manifest is unsigned, as before. Any old `manifest.json.sig` is deleted
because it would no longer match. If the key is set but signing fails, the build fails. It never
silently produces an unsigned release.

## Turning verification on for servers

Use either method (keys from both are combined):

1. **Bake the key into synus-link at build time:**
   `-ldflags "... -X github.com/synus/link/internal/update.ReleasePublicKey=<base64>"`.
   To list several keys, separate them with commas.
2. **Per server:** put `release.pub` at `/etc/synus/release.pub`. The file must be readable by
   the synus-link user and writable only by root.

Once a key is configured, every update goes through these steps before anything is downloaded:

1. synus-link fetches `GET /api/node/release-manifest?component=agent|link&version=<v>`. It sends
   the node bearer token. The body is the raw `manifest.json` bytes of the release that contains
   that version. The `X-Synus-Manifest-Signature` header carries the contents of
   `manifest.json.sig`.
2. The signature must verify with a configured key.
3. The manifest must name the announced version. For an agent update, `agent.version`/`agent.sha256`
   must match. For a link update, `link.version` and `link.<os>-<arch>.sha256` must match. The
   sha256 must equal the one in the hub's `update` frame. The download is then checked against
   that sha256, as before.

The update is refused with one of these error codes, sent to the hub as `update failed: <code>`:

| Code | Meaning | Retried? |
|---|---|---|
| `manifest_unavailable` | Manifest could not be fetched (old hub, network, 404) or was unsigned | yes, on the next announcement |
| `signature_invalid` | Bad signature, or the signed manifest does not cover this version/sha256 | no, until the hub announces a different version |
| `signing_key_invalid` | `/etc/synus/release.pub` or the baked-in key cannot be parsed | yes; updates stay blocked (fail closed) until it is fixed |

## Compatibility

- Servers without a key: no change, and the new endpoint is never called.
- New synus-link with a key, talking to a hub that does not serve the endpoint yet: updates are
  refused with `manifest_unavailable`. They are not marked as failed, so they resume once the hub
  serves signed manifests. Only configure keys after the hub side is deployed.
- Old synus-link: ignores `manifest.json.sig`.

## Hub-side requirements (not part of this change)

- Serve `GET /api/node/release-manifest` (node token auth) from the latest release, the pinned
  release or a history release that contains the requested component version. Return the
  original manifest bytes unchanged, plus the `.sig` contents in `X-Synus-Manifest-Signature`.
  Return 404 when no release contains that version.
- Keep `manifest.json.sig` and the **original manifest bytes** when archiving releases into
  history (`engine-go/internal/updates/history.go` currently re-serialises the manifest, which
  would break the signature).
- Dockerfile: pass the link version as the third argument of `write_manifest.sh` instead of
  rewriting `.link.version` with `jq` afterwards. The rewrite would break the signature, so
  otherwise run `sign_manifest.sh` after it. Provide the key as a BuildKit secret
  (`--mount=type=secret`), never as a build arg. Install `openssl` in the release stage, or
  sign in a stage that has Go.

## Not covered

- The first install (`install.sh` downloads `VERSION=latest`) and the installer's self-update
  are not signature-checked. They still rely on HTTPS and the sha256 in the hub manifest.
