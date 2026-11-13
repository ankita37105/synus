# tests/vps - real-install smoke test on WSL Ubuntu-24.04 (plan U24)

Installs Synus the way a user does (one-line install, SSH provisioning, systemd units, root broker) on a real
systemd Linux and drives the hub over its HTTP API like the browser would. Nothing here edits product code.

## Run (from Git Bash on Windows)

    bash tests/vps/run-wsl.sh                      # full run, steps 1-10 (about 1 hour)
    VPS_STAGE=prep bash tests/vps/run-wsl.sh       # prepare WSL, build, start hub + stub LLMs only
    VPS_STAGE=install bash tests/vps/run-wsl.sh    # also run the one-line install (step 1)

Knobs (see the header of run-wsl.sh): `VPS_HUB_SCHEME=https|http`, `VPS_NODE2=distro|skip`, `VPS_NODE2_FRESH=0`,
`VPS_SKIP_BUILD=1`, `VPS_DISTRO`. Exit codes: 0 pass, 1 check failed, 2 driver crash, 3 setup/build failed.
Logs land in `tests/vps/.last-run/` (git-ignored); known breakages are written to `FINDINGS.md`.

## Files

- `run-wsl.sh`    orchestrator on Windows: starts the distro, runs setup, makes the node-2 clone, builds, runs the phases, does the reboot (`wsl --terminate`), collects logs.
- `setup-wsl.sh`  inside WSL, idempotent: `systemd=true` in `/etc/wsl.conf`, build-essential (CGO), pinned Go, openssh-server on port 2222, python3 venv for the driver, rsync/jq/shellcheck, sudo user `vpsadmin` (random password in a root-only file).
- `wsl-prepare.sh` inside WSL: copies the repo to a WSL-local dir, builds the hub (`CGO_ENABLED=1 -tags sqlite_fts5`), builds two releases with `scripts/release/build_local.sh` (agent bundle via `build_bundle.sh`, `synus-link` cross-built), makes a dev CA trusted system-wide, installs systemd units for the hub, a TLS front and four stub LLMs (`tests/e2e/stub_llm.py`, one scripted tool command each; hub runs with `SYNUS_ALLOW_PRIVATE_HOSTS=1`).
- `tls_proxy.py`  stdlib TLS front so the installer sees a real `https://localhost:8443` hub.
- `driver.py`     the acceptance driver (`phase1`, `phase2`, `local-check`).

## Acceptance steps

1. One-line install with `--insecure-dev`: node online, phases reported.
2. Second node via SSH provisioning as non-root sudo user (sshd :2222) comes online.
3. Chat turn runs the terminal tool as `synus`; created file returns to chat.
4. Approval, stop, steer work.
5. Key push restarts the agent through the real `.path` units.
6. Agent update + link swap succeed; rollback works.
7. Re-run is idempotent (and `--reregister`).
8. After `wsl --terminate`, services come back.
9. Remote uninstall leaves no enabled units.
10. Journal, install log and state hold no plaintext keys.

## Notes

- The Windows PC is small: a build can fail with out-of-memory or VM-start timeouts; the scripts retry and `wsl --shutdown`.
- The node-2 base is exported once to `%LOCALAPPDATA%\synus-vps\node2-base.tar` and re-imported fresh each run.
- To remove everything: `wsl --unregister SynusVPS-Node2` and delete `%LOCALAPPDATA%\synus-vps`; inside Ubuntu-24.04 remove `/opt/synus-vps`, `/var/lib/synus-vps-test`, `/etc/synus-vps`, `synus-vps-*` units.
