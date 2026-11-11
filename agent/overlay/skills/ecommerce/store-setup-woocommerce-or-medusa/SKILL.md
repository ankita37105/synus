---
name: store-setup-woocommerce-or-medusa
description: "Install and configure a self-hosted store (WooCommerce or Medusa) on the VPS with Docker. Use when the user wants their own online shop running."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [ecommerce, woocommerce, wordpress, medusa, docker, postgres, mysql, store]
    related_skills: [docker-compose-app, vps-deploy-caddy, domain-ssl-setup, backups, product-listing-copy, order-email-templates]
---

# Store setup: WooCommerce or Medusa

Use when the user wants a self-hosted shop on this VPS. Both are free and open source; payment providers charge per transaction.

## 1. Pick the platform
- **WooCommerce** (WordPress + PHP + MySQL): non-technical owner, content + shop, huge plugin/theme ecosystem, admin UI out of the box. Default choice.
- **Medusa** (Node + Postgres + Redis, headless): developer-run store, custom storefront (Next.js starter), API-first, multi-region. Needs more RAM (2 GB+) and more maintenance.
Check resources first: `free -h; nproc; df -h ~; docker compose version`.

## 2. Inputs to ask for
Store name, domain (DNS is the user's job), currency, countries sold to, tax approach, shipping zones/rates, payment provider (Stripe, PayPal, etc.), admin email, legal pages they already have. Payment and SMTP credentials must be saved in Synus Settings -> Env; refer to them by label.

## 3. WooCommerce with Docker Compose
`~/synus/projects/<slug>/compose.yaml`:
```yaml
services:
  db:
    image: mariadb:11
    restart: unless-stopped
    env_file: .env          # MARIADB_DATABASE, MARIADB_USER, MARIADB_PASSWORD, MARIADB_ROOT_PASSWORD
    volumes: [db:/var/lib/mysql]
  wp:
    image: wordpress:php8.3-apache
    restart: unless-stopped
    depends_on: [db]
    ports: ["127.0.0.1:3200:80"]
    environment:
      WORDPRESS_DB_HOST: db
      WORDPRESS_DB_NAME: ${MARIADB_DATABASE}
      WORDPRESS_DB_USER: ${MARIADB_USER}
      WORDPRESS_DB_PASSWORD: ${MARIADB_PASSWORD}
    volumes: [wp:/var/www/html]
  cli:
    image: wordpress:cli-php8.3
    profiles: [tools]
    user: "33:33"
    depends_on: [db]
    environment: { WORDPRESS_DB_HOST: db, WORDPRESS_DB_NAME: "${MARIADB_DATABASE}", WORDPRESS_DB_USER: "${MARIADB_USER}", WORDPRESS_DB_PASSWORD: "${MARIADB_PASSWORD}" }
    volumes: [wp:/var/www/html]
volumes: { db: {}, wp: {} }
```
```bash
cd ~/synus/projects/<slug>
umask 077; python3 -c "import secrets;p=lambda:secrets.token_urlsafe(24);print(f'MARIADB_DATABASE=wp\nMARIADB_USER=wp\nMARIADB_PASSWORD={p()}\nMARIADB_ROOT_PASSWORD={p()}')" > .env
docker compose up -d && sleep 15
WP="docker compose run --rm cli wp"
ADMIN_PW=$(python3 -c "import secrets;print(secrets.token_urlsafe(18))")
$WP core install --url=https://shop.example.com --title="<Store>" --admin_user=admin --admin_email=<email> --admin_password="$ADMIN_PW" --skip-email
mkdir -p ~/synus/outputs/<slug> && (umask 077; printf 'url=https://shop.example.com/wp-admin\nuser=admin\npassword=%s\n' "$ADMIN_PW" > ~/synus/outputs/<slug>/admin-login.txt); unset ADMIN_PW
$WP plugin install woocommerce --activate
$WP option update woocommerce_currency USD
$WP option update woocommerce_default_country "US:CA"
$WP rewrite structure '/%postname%/'
```
Store the generated admin password in a file the user can retrieve (`~/synus/outputs/<slug>/admin-login.txt`, mode 600) and tell them to move it into their password manager and change it; never print it in chat or logs. Then: payment plugin (e.g. `woocommerce-gateway-stripe`, test mode first), SMTP plugin (e.g. `wp-mail-smtp`) for order emails, a light theme (Storefront or a block theme). Import products: Woo admin CSV importer or `$WP wc product create --user=admin ...`.

## 4. Medusa
```bash
cd ~/synus/projects && npx create-medusa-app@latest <slug> --with-nextjs-starter   # needs a reachable Postgres
```
Run Postgres and Redis via Docker bound to 127.0.0.1 (see `docker-compose-app`), put `DATABASE_URL`, `REDIS_URL`, `JWT_SECRET`, `COOKIE_SECRET` (random) in `.env`, then `npx medusa db:migrate` and `npx medusa user -e <email> -p <generated>` (generate the password in-script, deliver as above). Build (`npm run build`) and run backend and storefront as `systemd --user` services. Payments via the Stripe module/plugin for the installed Medusa version; check its docs (`npm view @medusajs/medusa version`).

## 5. Expose and harden
- Reverse proxy with Caddy (`vps-deploy-caddy`): shop domain -> 127.0.0.1:3200 (Woo) or storefront port; Medusa admin on a separate host with IP allowlist or basic auth if possible.
- WordPress: auto-updates for minor core + plugins, few plugins, `DISALLOW_FILE_EDIT`, a login rate-limit plugin, unique admin username in production.
- Nightly backups of DB dump + uploads volume (`backups` skill); test one restore.
- Legal pages: privacy, terms, returns/refunds, shipping, imprint where required. Provide templates marked as drafts; the user must review (not legal advice).

## 6. Definition of done
- `curl -sI https://<domain>` returns 200 with valid TLS; product page, cart and checkout load with no PHP/JS errors.
- A full test order succeeds in the payment provider's test mode and the customer + admin emails arrive.
- Tax, shipping and currency show correctly for at least two destinations.
- Backups scheduled and one restore verified; NOTES.md lists ports, services, compose commands, admin URL, update procedure.

## 7. Pitfalls
- Leaving payment gateway in live mode during testing, or in test mode at launch. Confirm with the user before switching to live.
- WordPress emails going to spam without SMTP + SPF/DKIM (tell the user the DNS records).
- Medusa major versions change APIs and plugin names; follow the docs for the installed version.
- Exposing MariaDB/Postgres/Redis ports publicly. Bind to 127.0.0.1 or the compose network only.

## 8. Safety
Ask before: going live, enabling real payments, buying themes/plugins/domains, sending emails to customers, deleting volumes, or opening firewall ports. Never print or commit `.env`, API keys or admin passwords; payment keys come from the vault by label only.
