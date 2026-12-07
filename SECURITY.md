# Security Policy

## Supported versions

Only the `main` branch is supported. Fixes land on `main` and ship in the next release. Please
test against current `main` before reporting.

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub Security Advisories:

<https://github.com/ankita37105/synus/security/advisories/new>

Do not open a public issue or pull request for a security problem, and do not post details
publicly until a fix is available. There is no email contact; private vulnerability reporting
is the only channel. Include what you found, the affected component, steps to reproduce and the
impact. We will acknowledge the report, work on a fix and credit you if you want.

## Scope

In scope:

- **Hub** (`engine-go`): auth, sessions, tenant isolation, stored keys, model proxy, updates.
- **Web panel** (`web-panel`): sealing of secrets in the browser, session handling.
- **synus-link** (`link`): node daemon, update verification, privileged broker requests.
- **Vault**: the Private Vault and the env/login vault (`synus-secrets`).
- **Installer** (`deploy/node/install.sh`, `uninstall.sh`, the root broker) and release scripts.

Out of scope: social engineering, denial of service by volume alone, issues that need root on
the user's own VPS (users are root there by design), and prompt injection with no bypass of an
approval or hard block. See `docs/SECURITY.md` for the full list of known limits and gaps.

## Security model in short

- **Keys used on Synus cloud** are encrypted at rest on the hub with AES-256-GCM, under keys
  derived from `SYNUS_MASTER_KEY`, and decrypted in memory per call.
- **Keys locked to a server** are encrypted in the browser to that server's public key, so the
  hub never stores them in readable form. They are deleted from the hub once the server confirms.
- **Releases can be signed** with an offline ed25519 key. With a public key configured,
  synus-link installs only updates listed in a signed manifest. See `docs/RELEASE-SIGNING.md`.
- The agent on a VPS runs without sudo. Root actions go through a scoped broker and need a
  per-request approval.

Full details, trust boundaries and known gaps: `docs/SECURITY.md`.

## Guidance for operators

- Never commit `.env` files, release signing keys (`release.key`) or any secret. Set secrets
  through your deployment environment.
- Keep `SYNUS_MASTER_KEY` stable. If it changes or is lost, every hub-stored key, connector
  token and vault key becomes unreadable and users must enter them again. If it is unset it is
  derived from `SYNUS_TOKEN_SECRET`, so changing that secret has the same effect.
- Rotate `SYNUS_TOKEN_SECRET` carefully: it signs session tokens, so rotating it logs everyone
  out. Do not rotate it if the master key is derived from it, unless you set `SYNUS_MASTER_KEY`
  to the old value first.
- Use strong secrets (at least 32 random bytes), two-factor login on GitHub and your host
  account, and back up the master key separately from the database.
