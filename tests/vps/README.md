# tests/vps - Synus node installer checks (real VPS or WSL)

Two things live here:

1. `check-vps.sh` - ONE script that checks the installer on a real systemd host: you point it at a VPS (or WSL) and it prints PASS/FAIL per check. Start here.
2. The older WSL end-to-end rig (`run-wsl.sh`, `driver.py`, ...): drives a locally built hub through chat turns, approvals, agent update. Needs the repo checkout and a built hub; see the end of this file.

## check-vps.sh against a real VPS

### What you need

- A **throw-away** Ubuntu 22.04+/Debian 12+ VPS (amd64 or arm64) with systemd, outbound HTTPS, 2 GB RAM or more. The script installs Synus, breaks and repairs it, reboots the machine, and finally runs `synus-uninstall --yes --purge` (deletes the `synus*` users, `/home/synus`, the install log). Do not use a server that has anything you care about.
- ssh access as `root`, or as a user with **passwordless sudo** (`sudo -n true` must work), with a key (no password prompts: ssh runs with `BatchMode=yes`).
- A Synus hub the VPS can reach over https, and a **fresh join token** from it (Add server in the app). The token is used once, by the `install` group.
- Git Bash / Linux / macOS shell with `ssh` on your machine. Nothing else is installed on your side.

### Run it (full run, about 15-30 minutes, mostly the install and the reboot)

```bash
export SYNUS_JOIN_TOKEN='<join token from the app>'      # env var only: never put it on the command line
bash tests/vps/check-vps.sh \
  --host 203.0.113.10 --user root --key ~/.ssh/id_ed25519 \
  --hub https://synus.example.com \
  --yes
echo "failed checks: $?"
```

`--yes` is required for ssh targets (it acknowledges that the host gets installed, repaired, rebooted and uninstalled).
The script copies itself to the host over the ssh channel (it does not leave files there, apart from short-lived
`/var/tmp/vps-check-*` and `/root/.synus-vps-*.sh` that it removes) and runs the checks as root.

Exit code = number of FAIL lines (capped at 255). `0` = everything that ran passed. Output looks like:

```
PASS  [units] synus-vaultd.service active
FAIL  [vault] vault.sock is 0660 synus-vault:synus-agent-vault -- wrong perms (/run/synus/vault.sock is [666 ...], want [...])
SKIP  [update] agent (venv) update + rollback -- needs the hub to announce a version: ...
RESULT: 112 passed, 1 failed, 1 skipped   (log: tests/vps/.last-run/check-vps-<timestamp>.log)
```

The log (git-ignored) has the same lines plus the raw stderr of each group. Secrets are never printed; the join token is sent on stdin and the script checks that it did not leak into the installer output or `/var/log/synus-install.log`.

### Options

| Option | Meaning |
|---|---|
| `--host H --user U --key FILE --port N` | ssh target (user defaults to `root`, port to 22). Extra ssh flags: `VPS_SSH_EXTRA="-J jump"` |
| `--wsl [DISTRO]` | WSL distro as root through `wsl.exe` (default `Ubuntu-24.04`, needs `systemd=true`). This is the default target when nothing is given |
| `--local` | the machine you are on (root or `sudo -n`); never reboots |
| `--hub URL` | hub base URL; used by `install` (with the token) and by `repair` (falls back to the hub in the node's `state.json`) |
| `--installer FILE` | use this `install.sh` (e.g. `deploy/node/install.sh` from your checkout) instead of `curl HUB/install.sh` |
| `--old-installer FILE` | an older release of `install.sh`: `repair` first installs it over the current install, then upgrades. Without it `repair` simulates an older install |
| `--install-args "..."` | extra installer flags, e.g. `--insecure-dev` (http://localhost hub), `--no-swap` |
| `--only a,b` / `--skip a,b` | pick groups (`install units vault dirs update reboot repair uninstall`) |
| `--no-reboot` | skip the reboot group |
| `--no-uninstall` | keep the install at the end |
| `--yes` | required for ssh targets |

Thresholds (env): `VPS_MAX_EXPOSURE_LINK` and `VPS_MAX_EXPOSURE_VAULTD` (default 4.5), `VPS_MAX_EXPOSURE_AGENT` (8.5; these are `systemd-analyze security` scores, lower is safer; the first real run should be used to calibrate them, the score is in the PASS/FAIL line), `VPS_REBOOT_TIMEOUT` (480 s), `VPS_SWAP_TIMEOUT` (150 s).

### What each group checks (in this order)

1. **install** - the real one-line install (`curl -fsSL --proto '=https' HUB/install.sh | bash -s -- --hub HUB`) exits 0, reaches `SYNUS_PHASE done`, prints the node fingerprint, leaks no token; install log is root 0600; `synus status` works; helper binaries are root-owned; the broker script passes `bash -n`. If no hub/token is given and Synus is already installed, this group is skipped and the rest checks the existing install. Regression checks: `synus-apply`/`synus-broker` have `StartLimitIntervalSec=0`, `synus-apply` has `SYNUS_OUTBOX`, the link journal has no "cannot give the socket to the agent group" warning since its last start, and `link.sock` is group `synus-spool` and writable by the agent.
2. **units** - `synus-link`, `synus-vaultd`, `synus-agent` active + enabled and running as the right accounts; the six `.path` units (broker, apply, agent-restart, agent-stop, host-uninstall, link-swap) watching; agent answers `/health` and listens on loopback only; link connected (`ctl/link-ok` equals the sha256 of the binary); no failed synus units; hardening directives read back from systemd (NoNewPrivileges, ProtectSystem=strict, empty capability set, MemoryDenyWriteExecute, ...) and the `systemd-analyze security` score is under the threshold; the agent and link have no sudo. Also launches `chrome-headless-shell` (`--dump-dom` of a `data:` URL) in a transient unit carrying the `synus-vault-browser@` `[Service]` properties (SKIP when the binary is absent).
3. **vault** - `synus-vault` account (no shell, locked, not in the agent/link groups); `/run/synus/vault.sock` is a socket `0660 synus-vault:synus-agent-vault` in a `0775 root:synus-vault` dir; the agent and the link can connect, `nobody` cannot; the agent/link cannot read `/var/lib/synus-vault` (0700) and the vault cannot read the link state or agent home. The vault's own browser (logins are typed there, never into the agent's browser): `synus-vault-browser` account (no shell, locked, in none of the other groups), its `0700` profile dir that neither the agent nor `synus-vault` can read, `synus-vault-browser.socket` active with `vault-browser.sock` `0660 root:synus-vault`, the `@` unit running as that account with a 3-minute limit and no capabilities and using the pipe (no TCP debugging port), and a root-owned browser binary the agent cannot write.
4. **dirs** - modes and owners of the link state, spool (and its inherited group), cron decisions, inbox (link writes, agent reads, agent cannot forge), outbox (agent writes, link reads, setgid group inheritance), `/etc/synus`, agent home and the broker queue; real write/read hand-offs across accounts. Regressions: a task dir (0755) and file (0644) created by the link in the inbox are readable by the agent; a file the agent creates in an outbox task dir is readable by the link (the mv-from-home case is not driven).
5. **update** - the `restart-agent` trigger file restarts the agent through the root `.path` unit; link self-update: a modified copy of the binary is staged and swapped in (`ok`, `.prev` is the old binary, link reconnects, vaultd restarted), a broken "update" that never reconnects is **rolled back** (about 60-90 s), then the original binary is restored. Needs the hub reachable. The agent venv update is not driven here (needs the hub to announce a version): use `driver.py phase1` step 6.
6. **reboot** - records a boot token and the node fingerprint, reboots (`systemctl reboot`, or `wsl --terminate`), waits for the host, then checks: units and path units active, `/run/synus/vault.sock` recreated with the right perms, agent healthy, link reconnected (fresh `link-ok`), fingerprint unchanged, **synus-vaultd started before the link and the agent**, no failed units, swapfile active if configured.
7. **repair** - makes the install look like an older one (no vault account/unit/socket, link unit with hardening removed, broker and `synus` CLI deleted, wrong inbox mode, no outbox), or uses `--old-installer`; checks the damage is real; re-runs the installer (no token needed, registration kept); re-runs units/vault/dirs checks (prefixed `after repair:`); node fingerprint and node token unchanged; a second run is idempotent.
8. **uninstall** - `synus-uninstall --yes --purge` exits 0; no `synus-*` unit files, units, binaries, state, spool, inbox/outbox, vault, broker queue, tmpfiles snippet, `/home/synus`, install log, swapfile or fstab entry remain; users `synus`, `synus-link`, `synus-vault`, `synus-vault-browser` and groups `synus-spool`, `synus-agent-vault` are gone; no processes as those users; nothing listens on 8650. Files the broker wrote in `/etc/synus-managed` are kept on purpose and are not checked.

### Against WSL (no VPS)

`bash tests/vps/check-vps.sh --wsl --hub http://127.0.0.1:18642 --install-args --insecure-dev --installer deploy/node/install.sh` with the hub running (see `run-wsl.sh VPS_STAGE=prep`). Do this only when the PC is idle: the install is heavy (apt, CPython 3.14, `uv sync`). The distro needs `systemd=true` in `/etc/wsl.conf` (`setup-wsl.sh` does that).

### Known limits

- The exposure thresholds are first guesses; adjust after the first run on your distro.
- Update/rollback of the **agent** and chat behaviour are covered by `driver.py`, not here.
- Not checked: Docker (`--with-docker`), browser libraries (`--with-browser`), nginx/certbot/ufw broker verbs (see `deploy/node/broker/test-broker.sh`).
- The `reboot` group waits for ssh to return; if the VPS gets a new host key or IP after reboot it fails with a clear message.

## signup_test.py: agent signup on a real node (no LLM)

Live check of `browser_vault` `create_login` (docs/specs/AGENT-SIGNUP.md) on a node that already has the agent and `synus-vaultd`. It serves a local signup site (`fixtures/signup_site.py`, 127.0.0.1, password rules `minlength: 12; required: lower; required: upper; required: digit;`), launches the agent's Chromium with remote debugging, attaches the agent's CDP supervisor and calls the tool dispatcher directly. It checks: success + `p_` handle + no password in the output, the submitted password meets the rules and equals the confirm field, `vaultd list` shows the login exactly once, `vaultd login` with the handle gets `logged_in`, and `create_login replaces=<handle>` keeps the handle and the NEW password logs in. Prints a PASS/FAIL table, exit 1 on failure.

```sh
ssh -i ~/.ssh/<test-key> root@<vps> 'mkdir -p /tmp/signup_test && chown synus: /tmp/signup_test'
scp -i ~/.ssh/<test-key> -r tests/vps/signup_test.py tests/vps/fixtures root@<vps>:/tmp/signup_test/
ssh -i ~/.ssh/<test-key> root@<vps> 'chown -R synus: /tmp/signup_test && sudo -u synus env HOME=/home/synus HERMES_HOME=/home/synus/.synus   /home/synus/.synus/current/.venv/bin/python /tmp/signup_test/signup_test.py'
```

Options: `--agent-dir` (dir with `tools/` and `agent/`; default `/home/synus/.synus/current`), `--socket` (default `/run/synus/vault.sock`), `--chrome`. It leaves two pending test logins (`e2e+<ts>@example.test`) in that node's vault inbox, so use a throw-away node.

## Older WSL end-to-end rig (hub + chat driver)

Installs Synus the way a user does (one-line install, SSH provisioning, systemd units, root broker) on WSL Ubuntu-24.04 and drives a locally built hub over its HTTP API like the browser would. Nothing here edits product code. It has never completed a full run yet; see `FINDINGS.md`.

    bash tests/vps/run-wsl.sh                      # full run, steps 1-10 (about 1 hour)
    VPS_STAGE=prep bash tests/vps/run-wsl.sh       # prepare WSL, build, start hub + stub LLMs only
    VPS_STAGE=install bash tests/vps/run-wsl.sh    # also run the one-line install (step 1)

Knobs (see the header of run-wsl.sh): `VPS_HUB_SCHEME=https|http`, `VPS_NODE2=distro|skip`, `VPS_NODE2_FRESH=0`, `VPS_SKIP_BUILD=1`, `VPS_DISTRO`. Exit codes: 0 pass, 1 check failed, 2 driver crash, 3 setup/build failed. Logs land in `tests/vps/.last-run/` (git-ignored).

### Files

- `check-vps.sh`  the real-VPS / WSL acceptance script described above.
- `run-wsl.sh`    orchestrator on Windows: starts the distro, runs setup, makes the node-2 clone, builds, runs the phases, does the reboot (`wsl --terminate`), collects logs.
- `setup-wsl.sh`  inside WSL, idempotent: `systemd=true`, build-essential, pinned Go, openssh-server on port 2222, python3 venv, rsync/jq/shellcheck, sudo user `vpsadmin`.
- `wsl-prepare.sh` inside WSL: copies the repo, builds the hub and two releases, makes a dev CA, installs systemd units for the hub, a TLS front and four stub LLMs.
- `tls_proxy.py`  stdlib TLS front so the installer sees a real `https://localhost:8443` hub.
- `driver.py`     the acceptance driver (`phase1`, `phase2`, `local-check`).

### Acceptance steps of the rig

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

To remove the rig's WSL state: `wsl --unregister SynusVPS-Node2`, delete `%LOCALAPPDATA%\synus-vps`; inside Ubuntu-24.04 remove `/opt/synus-vps`, `/var/lib/synus-vps-test`, `/etc/synus-vps`, `synus-vps-*` units.
