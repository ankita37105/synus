# Synus Agent: runtime requirements and what the node installer must do

Derived from `pyproject.toml`, `uv.lock`, `pm/lock.json` and upstream `scripts/install.sh` at base v0.23.1.
`scripts/synus/preflight.sh` checks the host against this file.

## Python

| | |
|---|---|
| `requires-python` | `>=3.11, <3.15` |
| **What to install** | **CPython 3.14, uv-managed** (`uv python install 3.14`; upstream's own lock pins 3.14.9 from python-build-standalone 20261021) |
| Why not 3.12 / 3.13 | They satisfy `requires-python`, but they are not usable: every core dependency in `[project].dependencies` (openai, httpx, rich, pydantic, jinja2, prompt_toolkit, cryptography, psutil, fastapi, ...) carries the marker `python_version >= '3.14'`, and `uv.lock` only has resolution markers for `>= 3.14`. A `pip install -e .` on 3.12/3.13 succeeds and installs almost nothing, then the agent fails at import. |
| Why not 3.11 | Same as above. |
| Upstream CI / Docker / `.python-version` | all 3.14 |
| Tested here | CPython 3.14.3 (CI uses `PYTHON_VERSION: "3.14"`) |

Do not use the distro's `python3`: Debian 12 ships 3.11, Ubuntu 22.04/24.04 ship 3.10/3.12. Let uv fetch a standalone build, so the node needs no root Python packages and no compiler.

## Install recipe (what `install.sh` on the node should run)

Run as the service user (`synus`), from the unpacked, checksum-verified bundle directory `$APP` (e.g. `/opt/synus-agent/versions/<version>`):

```bash
# 0. host check (exit 1 on a blocking problem; --json for the installer UI)
"$APP/scripts/synus/preflight.sh" --install-dir /opt/synus-agent --port "$SYNUS_API_SERVER_PORT" --json

# 1. uv (>= 0.11; upstream pins 0.13.5). Prefer the pinned release tarball over `curl | sh`.
#    linux-x64:  https://github.com/astral-sh/uv/releases/download/0.13.5/uv-x86_64-unknown-linux-gnu.tar.gz
#    linux-arm64: .../uv-aarch64-unknown-linux-gnu.tar.gz   (sha256 values: pm/lock.json "uv")

# 2. interpreter + hash-verified dependencies in one step, with an explicit interpreter.
#    The bundle ships .python-version=3.14, but never rely on it: pass --python.
export UV_PROJECT_ENVIRONMENT=/opt/synus-agent/venvs/<version>     # one venv per bundle version -> rollback
cd "$APP"
uv python install --no-bin --no-registry 3.14
uv sync --locked --no-dev --python 3.14 --extra messaging

# 3. overlay (persona, guide, skills, config) and API server settings
SYNUS_HOME=... SYNUS_WORKDIR=... SYNUS_API_SERVER_KEY=... SYNUS_PYTHON="$UV_PROJECT_ENVIRONMENT/bin/python" \
  "$APP/scripts/synus/install_overlay.sh"

# 4. smoke test, then switch the `current` symlink
"$UV_PROJECT_ENVIRONMENT/bin/synus" --version
```

Notes:

- `uv sync --locked` verifies `uv.lock` (hashes, exact pins) and was dry-run checked against this tree with uv 0.11.6. It installs the project editable; the bundle directory must therefore stay in place for the life of that venv.
- `--extra messaging` is the minimum for the API server: `aiohttp` lives only in the `messaging` extra (together with the chat-platform libraries). Add other extras only when a feature needs them. The upstream `pm` package can also prepare tools on demand, but the Synus install does not use `hermes pm`.
- Do not use `uv pip install -e .[...]` as the primary path: it ignores `uv.lock` and the exact pins.
- Upstream blocks wheel builds, so install from the source bundle (that is what `build_bundle.sh` produces).
- `synus update` is disabled by design; updates are new bundles + a new venv + a symlink switch.
- Set `UV_PYTHON_INSTALL_DIR` to a shared directory (e.g. `/opt/synus-agent/python`) so all versions reuse one interpreter.
- Node.js is not required for the API-server agent. Browser tools use Node 26 and Chromium, which the upstream `pm` fetches on demand; skip them unless a browser skill is wanted. The WhatsApp bridge (`scripts/whatsapp-bridge`) needs Node and is off by default.

## Operating system

- Linux, x86_64 or aarch64, **glibc >= 2.28** (Debian 10+/11+, Ubuntu 20.04+, RHEL/Rocky/Alma 8+). 64-bit only.
- musl (Alpine) is not supported by the Synus installer (upstream's Node runtime also needs the system libstdc++ there).
- systemd (the agent runs as `synus-agent.service`, or `synus-agent-<profile>.service`).
- macOS and Windows are development-only targets.

## System packages

| Package (Debian / RHEL names) | Needed | For |
|---|---|---|
| `ca-certificates` | required | every HTTPS call |
| `curl` | required | downloading uv, CPython, health checks |
| `tar`, `gzip` (and `xz-utils` / `xz`) | required | unpacking the bundle and uv's CPython archives |
| `bash` | required | installer scripts and the agent's terminal tool |
| `git` | strongly recommended | git-based tools and many skills use it |
| `procps` (`ps`) | recommended | process tools / watchdog |
| `libstdc++6` (`libstdc++`) | recommended | Node.js runtime for browser tools |
| `ripgrep` | optional | fast file search (the agent falls back to grep) |
| `tmux` | optional | interactive terminal sessions |
| `ffmpeg` | optional | voice / TTS / media skills only |
| `gcc`, `g++`, `make`, `python3-dev`, `libffi-dev` | not needed | only if a dependency has to be built from source; `uv.lock` resolves to prebuilt wheels on x86_64/aarch64 glibc |

Debian/Ubuntu one-liner for the essentials:
`apt-get install -y --no-install-recommends ca-certificates curl tar gzip xz-utils bash git procps libstdc++6 ripgrep`

## Resources

- RAM: 900 MiB minimum including swap (a "1 GB" VPS reports 900-990 MiB); dependency install peaks well above idle use); 2 GiB or more recommended.
- Disk: 3 GiB free under the install dir (CPython ~100 MB, venv ~1 GB with `messaging`, bundle, a second version kept for rollback).
- Network during install: `github.com` (uv and CPython releases), `pypi.org` and `files.pythonhosted.org` (wheels). At run time: the LLM provider only (updates, model catalog and telemetry are off by default).
- Ports: the API server binds `127.0.0.1:$API_SERVER_PORT` (default 8650) and refuses to start without `API_SERVER_KEY`.

## What `preflight.sh` checks

OS, CPU architecture, glibc vs musl and version, root/sudo, systemd, the required and optional tools above, CA bundle, uv version, whether a uv-managed CPython 3.14 exists, `SYNUS_PYTHON` (must be 3.14), RAM + swap, free disk under `--install-dir`, writable tmp, whether the API port is already taken, and with `--online` reachability of github.com / pypi.org / files.pythonhosted.org. Exit status 0 means "may install" (warnings allowed), 1 means do not install.
