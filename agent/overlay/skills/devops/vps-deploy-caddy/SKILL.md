---
name: vps-deploy-caddy
description: "Deploy a Node/Python/static web app on the VPS as a systemd user service behind a Caddy reverse proxy with automatic HTTPS."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [deploy, caddy, systemd, https, reverse-proxy, vps]
    related_skills: [domain-ssl-setup, docker-compose-app, monitoring]
---

# Deploy with systemd --user + Caddy

## Preflight
```bash
command -v caddy node python3 ; ss -ltn | awk 'NR>1{print $4}'   # what is installed, ports in use
sudo -n true 2>&1 | head -1                                      # do we have sudo?
systemctl is-active caddy                                        # is a system Caddy already running?
```
Pick a free port above 1024, e.g. 3100+. If Caddy already serves other sites, add to its config; never replace it.

## 1. App as a user service
`~/.config/systemd/user/<slug>.service`:
```ini
[Unit]
Description=<slug>
After=network.target
[Service]
WorkingDirectory=%h/synus/projects/<slug>
EnvironmentFile=%h/synus/projects/<slug>/.env
ExecStart=/usr/bin/env node server.js        # or: .venv/bin/uvicorn app.main:app --host 127.0.0.1 --port 3100
Restart=on-failure
RestartSec=3
StandardOutput=append:%h/synus/logs/<slug>.log
StandardError=inherit
[Install]
WantedBy=default.target
```
```bash
systemctl --user daemon-reload && systemctl --user enable --now <slug>
loginctl enable-linger "$USER"      # keeps it running after logout (may need sudo)
curl -sf http://127.0.0.1:3100/ >/dev/null && echo app ok
```
Bind to 127.0.0.1 only. `.env` mode 600.

## 2. Caddy
Caddyfile block (system Caddy: `/etc/caddy/Caddyfile`, needs sudo; ask first):
```
app.example.com {
    encode zstd gzip
    reverse_proxy 127.0.0.1:3100
    header { X-Content-Type-Options nosniff
             Referrer-Policy strict-origin-when-cross-origin
             -Server }
}
```
Static site instead: `root * /home/synus/synus/projects/<slug>/dist` + `file_server`.
Apply: `caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy`.
Without sudo: run a user Caddy on high ports (`caddy run --config ~/synus/Caddyfile` as a user service) and tell the user a root-owned proxy or port forward is needed for 80/443.
No domain yet: use `:8080 { reverse_proxy 127.0.0.1:3100 }` and tell the user the IP URL is HTTP only.

## 3. Verify (from outside the box if possible)
```bash
curl -sI https://app.example.com | head -5        # 200, valid TLS
journalctl --user -u <slug> -n 30 --no-pager
```
Confirm DNS first (see `domain-ssl-setup`); Caddy cannot issue a cert until the A/AAAA record points here and ports 80/443 are reachable.

## Quality bar
Service restarts on crash (`kill` it once and confirm), logs are findable, app not reachable directly on its port from outside (`curl http://<public-ip>:3100` must fail), rollback documented in NOTES.md (previous git tag + `systemctl --user restart`). Ask before opening 80/443 in a firewall.
