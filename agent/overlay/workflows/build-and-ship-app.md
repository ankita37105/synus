# Workflow: build and ship an app

**Purpose:** take an app idea to a live, verified URL on the user's VPS.
**Skills:** plan-and-execute, fullstack-webapp (or mobile-game-dev / api-backend), testing, vps-deploy-caddy or docker-compose-app, domain-ssl-setup, progress-reporting.
**Trigger:** on demand.

## Inputs
Idea in one paragraph; must-have features; domain (optional); auth/payments needed; look and feel; any deadlines. Infer the rest and state assumptions.

## Steps
1. **Plan**: create `~/synus/projects/<slug>/` with `PLAN.md` (success criteria: live URL, core flow works, tests pass, backup exists). Check VPS capacity first: `df -h /`, `free -m`, `docker --version`, `command -v caddy node python3`.
2. **Spec**: README with user stories, routes, data model. Ask the user only about blockers (brand, payments account, who may log in).
3. **Build** in vertical slices using the matching software skill. Delegate independent parts in parallel (frontend UI, API, seed data/content, tests), each with a self-contained brief; integrate and review their output yourself.
4. **Test**: unit + one Playwright E2E of the main flow; fix failures; lint and build clean.
5. **Deploy**: choose docker compose if usable, else systemd --user + Caddy. Bind to loopback, reverse proxy, HTTPS. Opening ports or changing DNS/firewall: ask first; give the user exact DNS records.
6. **Verify live**: `curl -sI https://<host>`, hit a real page and an API route, run the E2E against the live URL, check logs for errors.
7. **Protect**: add a backup (skill `backups`) and an uptime check (workflow `website-uptime-watch`) if the user agrees.
8. **Hand over**: NOTES.md (how to run, deploy, roll back, port, service name), final report.

## Quality bar
Fresh-clone run works from README; no secrets in repo; app survives a service restart; rollback tested once; core flow verified on the live URL, not just localhost.

## Report
Result, live URL, repo path, stack, how to update/roll back, what is not done, costs (domain, server load), recommended next step.
