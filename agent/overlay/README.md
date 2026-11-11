# Synus Agent overlay

Content layered on top of the Hermes Agent fork (MIT, Nous Research) to make it the Synus agent: persona, capability guide, skills, workflows, config template and MCP suggestions. Nothing in here changes Hermes code.

## Contents

| Path | What | Where it ends up on the VPS |
|---|---|---|
| `SOUL.md` | Synus persona. Contains `{{AGENT_NAME}}` (default `Synus`) | `$SYNUS_HOME/SOUL.md`, rendered, then used as `$HERMES_HOME/SOUL.md` |
| `SYNUS.md` | Capability guide read every session | `$SYNUS_HOME/SYNUS.md` (loaded by the agent every session; nothing is written to the workdir) |
| `skills/<domain>/<skill>/SKILL.md` | 31 skills in 10 domains (+ `DESCRIPTION.md` per domain, + `scripts/` where needed) | not copied; referenced via `skills.external_dirs` |
| `workflows/` | Markdown playbooks (build-and-ship-app, daily-seo-monitor, research-to-report, website-uptime-watch, weekly-backup) | `{{SYNUS_HOME}}/overlay/workflows/` |
| `config/config.yaml.tmpl` | Hermes config template | rendered to `$HERMES_HOME/config.yaml` |
| `mcp/recommended.md` | Optional MCP servers | documentation only |

Domains: software, devops, seo, marketing, research, data, science, docs, browser, project-management.

## How `scripts/synus/install_overlay.sh` should consume it

1. **SOUL.md**: replace `{{AGENT_NAME}}` with the configured name (default `Synus`), write to `$SYNUS_HOME/SOUL.md` and make `$HERMES_HOME/SOUL.md` that file (copy or symlink). Hermes does not template SOUL.md and loads it only from `HERMES_HOME`, so the substitution must happen at install time. Re-render when the user renames the agent.
2. **SYNUS.md**: copy it to `$SYNUS_HOME/SYNUS.md`. The Synus build of the agent loads that file as global context on every session (`synus_brand.load_global_context`), independent of the working directory, so no `<workdir>/.hermes.md` is written any more. The script removes a `<workdir>/.hermes.md` left by an earlier version, but only when it is byte-identical to the guide (current or previous); a user's own file is left alone. Separately, the agent accepts `SYNUS.md` / `.synus.md` (besides `.hermes.md`, `AGENTS.md`, `CLAUDE.md`) as a project context file in a working directory, so user projects can use Synus names; those files are write-protected for the agent like `AGENTS.md`.
3. **Skills**: no copy needed. The config template sets `skills.external_dirs: ["{{SYNUS_HOME}}/overlay/skills"]`. Hermes treats external dirs as read-only, local skills win on name collisions, and agent-created skills go to `$HERMES_HOME/skills`. Keep the `overlay` directory in place at that path (or copy it there).
4. **Config template**: substitute `{{PROVIDER}}`, `{{MODEL}}`, `{{BASE_URL}}`, `{{SYNUS_HOME}}`, `{{SYNUS_WORKDIR}}`, `{{APPROVAL_MODE}}` and write `$HERMES_HOME/config.yaml`. Put the user's LLM key in `$HERMES_HOME/.env` (mode 0600), never in the config. Also write `API_SERVER_ENABLED=true`, `API_SERVER_HOST=127.0.0.1`, `API_SERVER_PORT`, `API_SERVER_KEY` there. Fail the install if any `{{` remains in the rendered output (`grep -n '{{' config.yaml`).
5. **Helper scripts** (optional): copy `skills/devops/backups/scripts/backup.sh` and `skills/devops/monitoring/scripts/uptime_check.sh` to `~/synus/bin/` and `chmod +x`, since the workflows refer to them there.
6. **Vault contract** (daemon side): `~/.synus/secrets/env.json` mode 0600 owned by `synus`, an array of `{label, site_url, username, password}`; optionally a `synus-secrets` CLI (`list`, `run <label> -- cmd`) and `SYNUS_SECRET_<LABEL>_USERNAME/_PASSWORD` env vars. Permissions: `~/.synus/permissions.json` and/or a note in each task message (levels `auto`, `when_told`, `ask_first`, `hand_off`). These are contracts the guide and skills rely on; the daemon must implement them.

## Placeholders

`{{AGENT_NAME}}` (SOUL.md); `{{PROVIDER}}`, `{{MODEL}}`, `{{BASE_URL}}`, `{{SYNUS_HOME}}`, `{{SYNUS_WORKDIR}}`, `{{APPROVAL_MODE}}` (config template).
`SYNUS.md` and the skills use no placeholders. The workflows mention `{{SYNUS_HOME}}` once in the README as documentation only.

## Editing rules

Skills follow the agentskills.io/Hermes format: frontmatter `name`, `description`, `version`, `author`, `license`, `platforms`, `metadata.hermes.tags`, `metadata.hermes.related_skills`. Keep descriptions under about 150 characters (they are shown in the skills index every session). Names must be unique and match the directory name. Never put secrets in any overlay file.
