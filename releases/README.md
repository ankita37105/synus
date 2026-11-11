# releases/

The signed release that the hub image ships with. The Dockerfile copies `releases/current/` to
`/app/releases/` in the image. The hub serves from there whenever `SYNUS_BUNDLE_DIR` (`/data/bundles`
on the volume) has no release of its own, so adding a server works right after a deploy.

What is here:

- `current/manifest.json`: index of agent versions and synus-link binaries (the hub reads this).
- `current/synus-agent-<VERSION>.tar.gz`: the agent bundle, with `.manifest.json` and `.sig` sidecars.
- `current/synus-link-linux-amd64` and `synus-link-linux-arm64`: the node daemon, with sidecars.
- `current/install.sh`: the node installer, stamped with the release PUBLIC key (the hub substitutes its URL).

Every artifact is signed with the offline release key (Ed25519). Nodes verify the signature against the public
key compiled into their installer and refuse any artifact whose seq is not newer than the one they installed.
The private key is **not** in this repo, not on the hub, and not in the image.

## Which key

The public key that these artifacts are signed for:

- fingerprint: `CLBW-UVK6-YX7X-2QOM-YJTP-46BL-W2RU-MQP6`
- base64: `cpEJ0oHghhEFczIqxJ6yXqL3sh0aiSy2HPzrNiCKRHM=`

The private key lives in `.secrets/release/release.key` in this repo folder. `.secrets/` is gitignored
(never pushed) and restricted to the owner account. The hub and CI never see it.

**Back it up offline** (encrypted USB or password manager attachment). Losing it means existing servers can
never receive updates again: they keep running but cannot take any new release. A leaked key lets whoever has
it push malicious bundles to every server that trusts it, so rotate at once if it leaks (docs/DEPLOY.md,
"Key rotation").

## Cutting a new release

1. Bump `agent/SYNUS_VERSION` (format `vX.Y.Z-synus.N`) if the agent changed, and commit.
2. From the repo root, on the machine that holds the key. Commit first: `sign_local.sh` builds synus-link from
   the working tree of `link/`, so an uncommitted change would ship in the binaries. Then:

   ```sh
   bash scripts/release/sign_local.sh --key .secrets/release/release.key --out releases/current
   ```

   This builds the agent bundle from `agent/` (about 10 minutes on Windows), builds synus-link for linux
   amd64 and arm64 with the public key compiled in, signs all three, verifies every signature, stamps
   `install.sh` and writes `manifest.json`. Use `--bundle FILE` to reuse an already built tarball and
   `--link-version V` to set the link version (default: `git describe`, which says `-dirty` on an unclean tree).
   `--help` lists the rest.
3. Check that `releases/current/` holds the new version and no placeholder is left in `install.sh`:

   ```sh
   grep -c '__SYNUS_RELEASE_PUBKEY__' releases/current/install.sh   # expect 0
   ```

4. Commit `releases/current/` and deploy. The image picks up the new release on the next build.

`sign_local.sh` merges into the existing `manifest.json` in `--out`, so older versions stay listed. Each
version's files stay in `current/` for as long as they are listed. Keep only the versions you still need
(see "Size" below).

## Precedence on the hub

- Bundles and `manifest.json`: if `SYNUS_BUNDLE_DIR` has a `manifest.json`, the volume is used for everything
  (agent versions, `latest`). Otherwise the image's release (`SYNUS_BUILTIN_BUNDLE_DIR`, default `/app/releases`).
- synus-link binaries: the volume's file if present, else the image's.
- `install.sh`: the first **stamped** installer among `SYNUS_INSTALL_SCRIPT`, `SYNUS_BUNDLE_DIR/install.sh` and
  the image's copy. Unstamped templates are skipped.

To go back to the image's release after uploading files to the volume, delete `manifest.json` and `install.sh`
from the bundles volume. Files in the volume are not otherwise touched by the image.

## Size and git

The current agent bundle is about 23 MB and the two link binaries about 16 MB together. GitHub rejects files
over 100 MB and warns above 50 MB, so each release must stay under that. Every committed release adds its
size to the repo history. Prune versions you no longer need from `current/` before committing, or move
releases to Git LFS or a release store once they grow.

## Verify a file by hand

```sh
synus-release verify --pub .secrets/release/release.pub releases/current/synus-link-linux-amd64
synus-release fingerprint --pub .secrets/release/release.pub    # must match the fingerprint above
```

`synus-release` is built from `link/cmd/synus-release`. `sign_local.sh` builds it into a temp directory.
