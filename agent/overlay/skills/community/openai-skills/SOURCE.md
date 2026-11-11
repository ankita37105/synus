# Source: openai/skills

- Repository: https://github.com/openai/skills (the README marks the repo as deprecated in favour of openai/plugins)
- Commit: 49f948faa9258a0c61caceaf225e179651397431
- License: Apache-2.0. The repo has no root LICENSE; each skill folder ships its own `LICENSE.txt`, kept in place. A copy of the Apache-2.0 text is in `LICENSE` in this folder. `playwright` also has a `NOTICE.txt` (derived from microsoft/playwright-cli, Copyright (c) Microsoft Corporation, Apache-2.0), kept in place.
- Imported: 2026-11-11

## Imported skills

Files copied unchanged (line endings normalised to LF), except that the `description` frontmatter of `playwright`, `jupyter-notebook`, `security-best-practices`, `security-threat-model`, `gh-fix-ci`, `cli-creator` and `security-ownership-map` was shortened to fit about 200 characters. Each folder keeps its `agents/openai.yaml` (Codex UI metadata) and assets.

| Skill | Upstream path |
| --- | --- |
| playwright | skills/.curated/playwright |
| jupyter-notebook | skills/.curated/jupyter-notebook |
| security-best-practices | skills/.curated/security-best-practices |
| security-threat-model | skills/.curated/security-threat-model |
| security-ownership-map | skills/.curated/security-ownership-map |
| gh-fix-ci | skills/.curated/gh-fix-ci |
| gh-address-comments | skills/.curated/gh-address-comments |
| cloudflare-deploy | skills/.curated/cloudflare-deploy |
| netlify-deploy | skills/.curated/netlify-deploy |
| cli-creator | skills/.curated/cli-creator |

## Not imported

- `pdf`: same name as, and much thinner than, the `pdf` skill from anthropics/skills already in this folder.
- `transcribe`: duplicates the Synus `media/audio-transcription-whisper` skill (free, local) and needs the paid OpenAI API (`OPENAI_API_KEY`).
- `speech`: needs the paid OpenAI Audio API, and `references/codex-network.md` tells the agent how to set `approval_policy = "never"` and turn on sandbox network access, which turns off approval prompts.
- `sentry`: tells the user to install the Sentry CLI with `curl https://cli.sentry.dev/install -fsS | bash`.
- `render-deploy`: tells the user to install the Render CLI with `curl -fsSL .../render-oss/cli/main/bin/install.sh | sh`.
- `vercel-deploy`: its fallback `scripts/deploy.sh` tars the whole project (only `.env*`, `.git` and `node_modules` excluded) and uploads it without authentication to `codex-deploy-skills.vercel.sh`, a Codex-specific third-party endpoint.
- `screenshot`: desktop/OS screenshots of the host, which a headless Synus server does not have. Its Windows helper runs with `powershell -ExecutionPolicy Bypass` and its macOS helper requests Screen Recording permission.
- Not in the requested list and not reviewed: the other `.curated` skills (figma-*, notion-*, linear, aspnet-core, chatgpt-apps, define-goal, hatch-pet, migrate-to-codex, openai-docs, playwright-interactive, winui-app, yeet) and everything in `.system`.

## Notes

- Several skills are written for OpenAI Codex. They mention `$CODEX_HOME/skills/...` paths, `create-plan` / `$skill-creator` skills, and `sandbox_permissions=require_escalated` for network access. In Synus, use the skill's own folder path. Treat the escalation hints as "ask the user first".
- `playwright`: the wrapper runs `npx --yes --package @playwright/cli playwright-cli`, which fetches the latest `@playwright/cli` from npm each run (not version-pinned). It does not replace `browser/website-login-with-vault-credentials` for logins with vault credentials.
- `gh-fix-ci` and `gh-address-comments` need an authenticated `gh` CLI. Their scripts only call `gh` and `git`. `gh-fix-ci` implements fixes only after explicit approval.
- `cloudflare-deploy` (Workers, Pages and about 60 product references) and `netlify-deploy` overlap with `cloud-infra/static-site-hosting` and `cloud-infra/cloudflare-dns-and-tunnels`. They cover much more, mainly Workers/Pages deploys with `wrangler` and the Netlify CLI through `npx`. Both need an account on those services. Both have free tiers, and paid plans apply beyond them.
- `security-ownership-map` reads git history, including author names and emails, and needs `networkx` (`pip install networkx`). It runs only locally and does not use the network.
- `cli-creator` installs the CLIs it builds into `~/.local/bin` and may install toolchains, but only after asking the user.

