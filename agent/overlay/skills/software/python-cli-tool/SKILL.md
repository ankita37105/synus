---
name: python-cli-tool
description: "Create a clean, tested, installable Python command-line tool with uv, argparse/typer and pytest."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [python, cli, packaging, uv, pytest]
    related_skills: [testing, debugging]
---

# Python CLI tool

## Layout
```
<slug>/
  pyproject.toml
  src/<pkg>/__init__.py  cli.py  core.py
  tests/test_core.py  tests/test_cli.py
  README.md
```
Logic lives in `core.py` (pure, testable); `cli.py` only parses args, calls core, prints, sets exit code.

## Steps
1. `uv init --package <slug> && cd <slug>` (or `python3 -m venv .venv`). `uv add typer` for rich CLIs, else stdlib `argparse` (zero deps wins for small tools). Dev: `uv add --dev pytest ruff`.
2. `pyproject.toml`: `[project.scripts] <cmd> = "<pkg>.cli:main"`, `requires-python = ">=3.10"`.
3. CLI contract: `--help` with examples; subcommands for distinct verbs; `--json` for machine output; data on stdout, logs/errors on stderr; exit 0 ok, 1 runtime error, 2 usage error; read stdin when arg is `-`; `--version`.
4. Errors: catch expected failures, print one clear line (no traceback unless `--debug`).
5. Tests: unit-test core with pytest; test CLI with `subprocess.run([sys.executable, "-m", "<pkg>.cli", ...])` or typer's `CliRunner`; cover bad input and empty input.
6. `uv run ruff check . && uv run ruff format . && uv run pytest -q`.
7. Install and smoke test: `uv tool install .` (or `pipx install .`), run `<cmd> --help` and one real example from a different directory.

## Quality bar
- README has install, 3 usage examples, exit codes.
- No hard-coded paths; respect `XDG_CONFIG_HOME`; secrets from env vars only, never flags.
- Works offline unless it must not; timeouts on every network call.
- Idempotent where possible; `--dry-run` for anything that writes or deletes.
