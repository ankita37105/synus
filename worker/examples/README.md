# Worker examples

Example task definitions for `nx-worker`, written against the tools in
`worker/nx_worker/tools/` and the SKILL.md format in `worker/nx_worker/skills.py`.

| Skill | Tools used | Purpose |
|-------|-----------|---------|
| `competitor-price-scrape` | `browser_scrape`, `browser_navigate`, `exec_python` | Daily competitor price table with change detection |
| `morning-summary` | `browser_scrape`, `browser_navigate`, `exec_python` | Short briefing from news pages |
| `site-health-check` | `browser_navigate`, `browser_screenshot`, `exec_shell` | Smoke test of public pages |
| `weekly-link-audit` | `browser_scrape`, `exec_python` | Broken-link report for one page |

`cron_jobs.md` shows how to schedule each one with `cron_schedule`.

## Install the skills

The loader reads `<skills_dir>/<name>/SKILL.md`, where `skills_dir` is `NX_SKILLS_DIR`
(default `skills`, relative to the worker's working directory). Point it here:

```sh
cd worker
export NX_SKILLS_DIR="$PWD/examples/skills"
python -m nx_worker
```

Or copy them into your own directory (for Docker, a mounted volume):

```sh
cp -r examples/skills/* /path/to/skills/
```

## Check they parse

```sh
cd worker
NX_SKILLS_DIR=examples/skills python - <<'PY'
from nx_worker.skills import load_all
from nx_worker.tools import tool_names
known = set(tool_names())
for s in load_all():
    missing = [t for t in s.tools if t not in known]
    print(s.name, "OK" if not missing else f"unknown tools: {missing}")
PY
```

## Notes

- Front matter is flat `key: value` lines; `tools` is a comma-separated list of registered tool names.
- Skills are instructions for the model. The tools do the I/O: browser tools only reach public http(s) hosts, and `exec_python` / `exec_shell` run in a throw-away directory with a scrubbed environment, so nothing persists between calls.
- You can also create a skill at runtime with the `skill_create` tool (`name`, `description`, `steps`, optional `tools`).
