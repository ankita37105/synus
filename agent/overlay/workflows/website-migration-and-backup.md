# Workflow: website migration and backup

**Purpose:** move a website to the user's VPS (or between hosts) with a verified backup first, minimal downtime, and an easy rollback.
**Skills:** backups, database-backup-and-restore, migration-planning, docker-compose-app or vps-deploy-caddy, domain-ssl-setup, cloudflare-dns-and-tunnels (if used), technical-seo-audit, monitoring, progress-reporting.
**Trigger:** on demand.

## Inputs
Site type (static, WordPress, Node, other) and current host; access method to the old site (SSH or panel login by vault label, or an export file); database type; domain and DNS provider; acceptable downtime window; what must not change (URLs, email, redirects).

## Steps
1. **Inventory**: list pages and URLs (sitemap crawl), database, uploads, cron jobs, email DNS records (MX, SPF, DKIM). Save `~/synus/projects/<slug>/INVENTORY.md`.
2. **Backup first**: full files and database dump with `backups` and `database-backup-and-restore`; store sha256, a copy off the old host, and a tested restore in a scratch directory. No backup, no migration.
3. **Plan**: `migration-planning`: cutover steps, TTL lowering (to 300 s a day ahead), rollback plan, verification list.
4. **Stage**: deploy the copy on the VPS on a loopback port behind Caddy using a staging hostname or a hosts-file test. Fix paths, URLs and environment.
5. **Compare**: crawl old and new, diff status codes, titles, canonicals, redirects (`technical-seo-audit/scripts/audit_page.py`), and test forms, login and checkout.
6. **Cutover**: freeze content on the old site, take a final delta backup and sync, give the user the exact DNS records, wait for propagation, issue TLS (`domain-ssl-setup`).
7. **Verify live**: `curl -sI https://<host>`, key pages, redirects, mail still flowing, logs clean. Keep the old host untouched for at least 7 days.
8. **Protect**: schedule `weekly-backup.md` and `website-uptime-watch.md` for the new site.

## Checkpoints (stop and ask)
- Before any DNS change, lowering TTL, or pointing the domain (user does it or approves).
- Before touching the old host beyond reads and exports; never delete or shut it down.
- Before overwriting an existing site or database on the VPS.
- Before the cutover itself, with downtime window and rollback stated.
- Before opening ports or changing the firewall.

## Definition of done
Live site matches the old one on the verification list; verified backup of the old site exists off-host; restore proven; redirects and TLS valid; monitoring and backups scheduled; rollback instructions in NOTES.md.

## Report
Result and URL; what was moved; backup locations and the restore test result; differences found and fixed; DNS records set; when the old host can be retired (user's decision).
