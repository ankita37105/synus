---
name: cloudflare-dns-and-tunnels
description: "Manage Cloudflare DNS records via API and expose VPS apps through a Cloudflare Tunnel (cloudflared) without opening ports."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [cloudflare, dns, tunnel, cloudflared, zero-trust, networking, tls]
    related_skills: [domain-ssl-setup, vps-deploy-caddy, docker-compose-app, server-hardening-checklist, static-site-hosting]
---

# Cloudflare DNS and tunnels

Use when the user's domain is on Cloudflare and they want DNS records listed, added or fixed, or want an app on this VPS reachable at `https://app.example.com` without opening inbound ports (Cloudflare Tunnel). Also useful when the VPS is behind NAT or the firewall must stay closed.

## 1. Ask for (once)
- Domain (zone) and hostname(s) wanted, and which local service/port each maps to (`app.example.com -> 127.0.0.1:3000`).
- A vault label holding a Cloudflare **API token** (not the global API key) scoped to that zone only: `Zone:DNS:Edit` (+ `Zone:Zone:Read`); for tunnels via API also `Account:Cloudflare Tunnel:Edit`. If missing, ask the user to create it in the Cloudflare dashboard (My Profile -> API Tokens) and save it in Synus Settings -> Env. Never ask for the account password.
- Whether Cloudflare Access (login wall) should protect the hostname (recommended for admin UIs).

## 2. DNS via API (read first, change second)
Load the token from the vault inside the script, never on the command line. `scripts/cf_dns.py` (stdlib only) does this:
```bash
S=<skill_dir>/scripts/cf_dns.py
python3 $S --label cloudflare list example.com                      # read-only
python3 $S --label cloudflare upsert example.com app.example.com CNAME <tunnel-id>.cfargotunnel.com --proxied
python3 $S --label cloudflare upsert example.com www.example.com A 203.0.113.10 --proxied --dry-run
```
- Always run `list` and show the user the current records that would change. `upsert` prints the diff and needs `--yes` to apply (no `--yes` = dry run).
- Changing DNS is always ask-first (SYNUS.md section 7): state record, old value, new value, then wait for approval.
- Verify: `dig +short app.example.com @1.1.1.1` and `dig +short app.example.com @8.8.8.8` (apt `dnsutils`). Proxied records return Cloudflare IPs, not the VPS IP; that is expected.
- Never delete records you did not create without explicit approval. MX/TXT (SPF, DKIM, DMARC) records carry email: do not touch them unless asked.

## 3. Cloudflare Tunnel (no open ports)
1. Install `cloudflared` user-level (no sudo needed):
   ```bash
   mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/cloudflared \
     https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64 && chmod +x ~/.local/bin/cloudflared
   cloudflared --version
   ```
   (arm64: `cloudflared-linux-arm64`. Or the official apt repo `pkg.cloudflare.com` if sudo is allowed; ask first.)
2. Pick one setup mode:
   - **Dashboard-managed (simplest, recommended):** user creates the tunnel in Zero Trust -> Networks -> Tunnels and saves the tunnel **token** in the vault (label e.g. `cf-tunnel`). Public hostnames are configured in the dashboard. Run with the token via environment only (`TUNNEL_TOKEN`), never as `--token` on the command line.
   - **Locally-managed:** `cloudflared tunnel login` (opens a browser URL; the user must complete it), `cloudflared tunnel create <slug>`, `cloudflared tunnel route dns <slug> app.example.com`, then write `~/.cloudflared/config.yml`:
     ```yaml
     tunnel: <TUNNEL_ID>
     credentials-file: /home/synus/.cloudflared/<TUNNEL_ID>.json
     ingress:
       - hostname: app.example.com
         service: http://127.0.0.1:3000
       - service: http_status:404
     ```
     Validate: `cloudflared tunnel ingress validate` and `cloudflared tunnel ingress rule https://app.example.com`.
3. Run as a `systemd --user` service (`~/.config/systemd/user/cloudflared-<slug>.service`):
   ```ini
   [Unit]
   Description=Cloudflare Tunnel <slug>
   After=network-online.target
   [Service]
   EnvironmentFile=%h/.synus/run/cloudflared-<slug>.env
   ExecStart=%h/.local/bin/cloudflared --no-autoupdate tunnel run
   Restart=on-failure
   RestartSec=5
   [Install]
   WantedBy=default.target
   ```
   For dashboard mode, a small script writes `TUNNEL_TOKEN=...` from the vault into `~/.synus/run/cloudflared-<slug>.env` (mode 600, never committed, never printed). For local mode, use `ExecStart=... tunnel --config %h/.cloudflared/config.yml run` and drop the EnvironmentFile line.
   `systemctl --user daemon-reload && systemctl --user enable --now cloudflared-<slug>`; `loginctl enable-linger synus` once if allowed.
4. Keep the app bound to `127.0.0.1`. The tunnel connects outbound, so no inbound port is needed; tell the user this means the firewall can stay closed.
5. Protect admin or internal tools with Cloudflare Access (Zero Trust -> Access -> Applications, email OTP policy for the user's address). That is a dashboard step: give exact instructions.

## Definition of done
- `curl -sI https://app.example.com` returns the app's status from outside (or Access login page if protected); TLS valid.
- `systemctl --user status cloudflared-<slug>` active; `journalctl --user -u cloudflared-<slug> -n 20` shows registered connections; survives `systemctl --user restart`.
- DNS records match what the user approved (`list` output saved to NOTES.md without secrets). NOTES.md records tunnel name/ID, hostnames, local ports, service name, vault label used.

## Pitfalls
- A proxied CNAME to `<id>.cfargotunnel.com` is required; DNS-only (grey cloud) does not work for tunnels.
- Existing A/AAAA record for the same name conflicts with the CNAME; show it and ask before replacing.
- Caddy/Let's Encrypt HTTP challenge fails behind a proxied record; with a tunnel, Cloudflare terminates TLS, so serve plain HTTP on localhost or use a DNS challenge.
- SSL mode "Flexible" + an app redirecting to HTTPS gives redirect loops; prefer "Full (strict)" when the origin has a real cert.
- Free plan limits: 100 MB request body, websockets OK, long-lived uploads may time out. Cloudflare terms forbid serving mainly large video/media through the free CDN.
- Propagation: proxied changes are near instant; TTL on DNS-only records can delay. Check from several resolvers before declaring failure.
- `cloudflared` auto-update fails without write access to its path; use `--no-autoupdate` and update it on purpose.

## Safety
- Token by vault label only; never print it, put it in argv, URLs, git or logs. Scope tokens to one zone, least privilege.
- DNS changes, new public hostnames and disabling Access are public-facing: ask first, state exactly what becomes reachable.
- Never expose databases, admin panels or SSH publicly through the tunnel without Access in front.
- Only manage zones the user owns; do not probe or enumerate other people's domains.
