# Synus workflows

Workflows are markdown playbooks: end-to-end procedures that combine skills, subagents and the scheduler. They are not auto-loaded as skills. The Synus app can start one by sending its text (or a "run workflow X" instruction) as a task, and the agent may read them from `{{SYNUS_HOME}}/overlay/workflows/`. Recurring ones are meant to be registered as scheduled jobs (`cronjob_manage`), with the "Job prompt" section used as the prompt and the listed skills attached.

Format of every file: Purpose, Inputs, Trigger, Steps, Job prompt (when recurring), Quality bar, Report.

| File | Trigger | What it does |
|---|---|---|
| build-and-ship-app.md | On demand | Spec -> build -> test -> deploy on the VPS -> verify -> hand over |
| daily-seo-monitor.md | Cron, daily | Crawl, check rankings/indexing/errors, report only changes |
| research-to-report.md | On demand | Parallel research with subagents -> verified report document |
| website-uptime-watch.md | Cron, every 5-15 min | Uptime/TLS/disk checks, alert on state change |
| weekly-backup.md | Cron, weekly | Back up, copy off-box, test restore, report |

Conventions: projects in `~/synus/projects/<slug>/`, logs in `~/synus/logs/`, deliverables in `~/synus/outputs/<slug>/`, secrets only by vault label (see SYNUS.md).
