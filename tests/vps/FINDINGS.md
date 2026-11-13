# U24 prep dry run findings (2026-11-12)

Dry run command: `VPS_STAGE=prep bash tests/vps/run-wsl.sh`

## Blocked: WSL VM would not start (host problem, not product)
- `wsl -d Ubuntu-24.04 -u root -- true` failed 3 times (and a manual retry) with
  `Wsl/Service/CreateInstance/CreateVm/HCS_E_CONNECTION_TIMEOUT`, each after `wsl --shutdown`.
- The Windows host was heavily loaded by ~15 parallel agents (even `tasklist`/`wmic`-type commands took >60 s);
  `~/.wslconfig` asks for memory=3GB, processors=2, swap=2GB.
- Consequence: setup-wsl.sh, the hub build, the bundle/link build and the one-line install were NOT exercised.
  No product breakages were observed yet. Only static checks ran: `bash -n` on all three scripts and a Python parse of driver.py pass.
- Re-run when the other units are done and the host is idle: `VPS_STAGE=prep bash tests/vps/run-wsl.sh`, then
  `VPS_STAGE=install ...`, then the full run.

## Harness notes
- run-wsl.sh retries VM start 3 times with `wsl --shutdown` (about 90 s each) before giving up with exit 3.
- Not yet verified on a live system: the Go version pin (1.27.3) download, the rsync of the repo copy, `build_local.sh --out`,
  the node-2 clone export/import, the TLS front. Expect first-run fixes in the harness itself.
