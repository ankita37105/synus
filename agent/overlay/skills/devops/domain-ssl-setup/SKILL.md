---
name: domain-ssl-setup
description: "Point a domain at the VPS and get valid HTTPS: DNS records to give the user, propagation checks, certificate verification."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [dns, domain, ssl, tls, https, caddy, letsencrypt]
    related_skills: [vps-deploy-caddy, monitoring]
---

# Domain and SSL

You do not own the user's registrar account. Give exact instructions, then verify.

## 1. Gather
- Domain/subdomain wanted. Server public IPs: `curl -4 -s https://ifconfig.me ; curl -6 -s https://ifconfig.me`.
- Is something already listening on 80/443? `ss -ltnp | grep -E ':(80|443)\b'`.

## 2. Tell the user the records
| Type | Name | Value |
|------|------|-------|
| A | `app` (or `@`) | `<IPv4>` |
| AAAA | `app` (or `@`) | `<IPv6>` (only if the server really has one) |
Optional `CNAME www -> app.example.com`. If they use Cloudflare, start with the proxy off (grey cloud) until the certificate issues, then SSL mode "Full (strict)". Remove stale AAAA records that point elsewhere; they break issuance.

## 3. Check propagation
```bash
dig +short A app.example.com @1.1.1.1 ; dig +short A app.example.com @8.8.8.8
dig +short CAA example.com                      # a CAA record must allow letsencrypt.org
```
Wait and re-check on a schedule (do not busy-loop); typical 1-30 min, up to hours.

## 4. Certificates
With Caddy: certificates are automatic once DNS points here and ports 80 and 443 are open (opening a firewall port: ask first). Check `journalctl -u caddy -n 50` for ACME errors. Use staging (`acme_ca https://acme-staging-v02.api.letsencrypt.org/directory`) when debugging to avoid rate limits.
Without Caddy: `certbot --nginx -d app.example.com` (needs root; ask) or `certbot certonly --standalone`.

## 5. Verify
```bash
curl -sI https://app.example.com | head -3
echo | openssl s_client -connect app.example.com:443 -servername app.example.com 2>/dev/null | openssl x509 -noout -issuer -dates -subject
curl -sI http://app.example.com | grep -i location       # redirects to https
```
Report: URL, issuer, expiry date, and that auto-renewal is handled by Caddy/certbot timer (`systemctl list-timers | grep certbot`). Add an expiry check to `monitoring`.
