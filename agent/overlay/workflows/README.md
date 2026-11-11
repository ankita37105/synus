# Synus workflows

Workflows are markdown playbooks: end-to-end procedures that combine skills, subagents and the scheduler. They are not auto-loaded as skills. The Synus app can start one by sending its text (or a "run workflow X" instruction) as a task, and the agent may read them from `{{SYNUS_HOME}}/overlay/workflows/`. Recurring ones are meant to be registered as scheduled jobs (`cronjob_manage`), with the "Job prompt" section used as the prompt and the listed skills attached.

Format of every file: Purpose, Skills, Trigger, Inputs, Steps, Job prompt (when recurring), Report. The original five end with a Quality bar; the newer ones use "Checkpoints (stop and ask)" for costly, public or destructive actions and "Definition of done" in its place. Drafting workflows never publish, send or post without explicit approval.

| File | Trigger | What it does |
|---|---|---|
| build-and-ship-app.md | On demand | Spec -> build -> test -> deploy on the VPS -> verify -> hand over |
| daily-seo-monitor.md | Cron, daily | Crawl, check rankings/indexing/errors, report only changes |
| research-to-report.md | On demand | Parallel research with subagents -> verified report document |
| website-uptime-watch.md | Cron, every 5-15 min | Uptime/TLS/disk checks, alert on state change |
| weekly-backup.md | Cron, weekly | Back up, copy off-box, test restore, report |
| ship-a-saas-mvp.md | On demand | Scope -> data model -> build -> legal drafts -> deploy -> go live with checkpoints |
| mobile-game-from-idea-to-apk.md | On demand | GDD -> web prototype -> assets -> signed APK -> store listing assets |
| weekly-competitor-digest.md | Cron, weekly | Snapshot competitor pages, diff, verified digest of changes |
| seo-content-pipeline.md | On demand (batch) | Keywords -> briefs -> drafts -> verified, optimized articles queued, never published |
| social-media-week-plan.md | On demand or cron, weekly | Week calendar, captions, visuals, drafts for approval |
| invoice-and-expense-monthly-close.md | On demand or cron, monthly | Clean, reconcile, categorize, draft reminders, summary pack |
| research-paper-summary-pack.md | On demand | Per-paper cards -> verified cross-paper synthesis and reading list |
| website-migration-and-backup.md | On demand | Verified backup -> staging -> compare -> DNS cutover -> rollback ready |
| data-dashboard-from-csv.md | On demand | Profile and clean CSV -> reconciled KPIs -> dashboard |
| multi-server-heavy-build.md | On demand | Delegate heavy builds/tests to another server with `synus-delegate`, verify results |

Conventions: projects in `~/synus/projects/<slug>/`, logs in `~/synus/logs/`, deliverables in `~/synus/outputs/<slug>/`, secrets only by vault label (see SYNUS.md).
