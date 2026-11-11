---
name: static-site-hosting
description: "Build and host a static site on the VPS with Caddy, or on free hosts (Cloudflare Pages, GitHub Pages, Netlify), with TLS and caching."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [static-site, hosting, caddy, cloudflare-pages, github-pages, netlify, astro, hugo, cdn]
    related_skills: [vps-deploy-caddy, domain-ssl-setup, cloudflare-dns-and-tunnels, s3-compatible-storage-setup, fullstack-webapp, web-app-security-headers-check]
---

# Static site hosting

Use when the user wants a site with no server-side code (landing page, portfolio, docs, blog, a built SPA) published at a URL. If it needs a database, login or API, use `fullstack-webapp` instead.

## 1. Ask for (once)
- Source: existing repo/folder, or build a new site (plain HTML, Astro, Hugo, Eleventy, MkDocs, Vite SPA).
- Target domain or subdomain, or a free `*.pages.dev` / `*.github.io` / `*.netlify.app` URL for now.
- Where to host. Default decision:
  - **This VPS + Caddy:** Caddy already runs here, the user wants everything on one box, or needs custom server rules.
  - **Cloudflare Pages / GitHub Pages / Netlify (free tiers):** global CDN, no server upkeep, survives VPS outages. Needs an account on that service (the user creates it; never create accounts for them) and a vault label with a deploy token.
- Confirmation that the content is theirs to publish. Publishing is public: always ask before the first deploy.

## 2. Build
```bash
P=~/synus/projects/<slug>; mkdir -p $P && cd $P && git init -q
# Astro:  npm create astro@latest . -- --template minimal --install --no-git --yes && npm run build    # -> dist/
# Hugo:   install the extended release tarball from github.com/gohugoio/hugo into ~/.local/bin; hugo new site . --force ; hugo --minify   # -> public/
# MkDocs: uv init -q && uv add mkdocs-material && uv run mkdocs new . && uv run mkdocs build   # -> site/
# Plain:  site/index.html, site/404.html, site/assets/
```
Before publishing: broken links (`npx --yes linkinator ./dist --recurse`), `<title>` and meta description per page, favicon, `robots.txt`, `sitemap.xml`, a real 404 page, mobile layout at 375px, compressed images (apt `webp` -> `cwebp -q 80 in.png -o out.webp`). Commit.

## 3a. Host on the VPS with Caddy
1. Check the build exists, then deploy: `test -f dist/index.html && rsync -a --delete dist/ ~/synus/sites/<slug>/` (`--delete` only touches this site's own dir).
2. Caddy site block (system Caddy: ask before editing `/etc/caddy/Caddyfile`; user-level Caddy: `~/synus/caddy/Caddyfile`):
   ```
   example.com, www.example.com {
       root * /home/synus/synus/sites/<slug>
       encode zstd gzip
       try_files {path} {path}.html {path}/index.html
       file_server
       header {
           Strict-Transport-Security "max-age=31536000"
           X-Content-Type-Options nosniff
           Referrer-Policy strict-origin-when-cross-origin
           -Server
       }
       @assets path /assets/* /_astro/* *.css *.js *.woff2 *.png *.jpg *.webp *.svg
       header @assets Cache-Control "public, max-age=31536000, immutable"
       handle_errors {
           rewrite * /404.html
           file_server
       }
   }
   ```
   SPA only: change `try_files` to `try_files {path} /index.html`. Hashed asset names are required for `immutable` caching; otherwise use `max-age=3600`.
3. `caddy validate --config <file> --adapter caddyfile`, then `caddy reload --config <file>` (or `sudo -n systemctl reload caddy`). If system Caddy cannot read the home dir, say which `chmod o+x` is needed and ask, or use a user-level Caddy.
4. DNS: give the user the A/AAAA records for the VPS IP (`domain-ssl-setup`), or publish through `cloudflare-dns-and-tunnels` without opening ports.

## 3b. Host on a free static host (deploy token from the vault, passed via environment only)
- Cloudflare Pages: env `CLOUDFLARE_API_TOKEN` (Pages:Edit) and `CLOUDFLARE_ACCOUNT_ID`, then `npx --yes wrangler pages project create <slug> --production-branch main` (once) and `npx --yes wrangler pages deploy dist --project-name <slug> --branch main`. Custom domain: Pages project -> Custom domains.
- GitHub Pages: push to a repo the user owns; add `.github/workflows/pages.yml` using `actions/configure-pages`, `actions/upload-pages-artifact` and `actions/deploy-pages`; repo Settings -> Pages -> Source: GitHub Actions. Authenticate pushes with a credential helper or `GIT_ASKPASS` script reading the vault, never a token in the remote URL.
- Netlify: env `NETLIFY_AUTH_TOKEN`, then `npx --yes netlify-cli deploy --dir dist --site <site-id> --prod`.
- Large media: keep it out of git; put it in object storage (`s3-compatible-storage-setup`).

## Definition of done
- `curl -sI https://<host>/` returns 200 with a valid certificate; `curl -sI https://<host>/does-not-exist` returns 404 with the custom page; `http://` redirects to `https://`.
- Assets return long-lived `Cache-Control`; HTML does not, so updates appear immediately.
- Link check clean; `curl -s https://<host>/ | grep -i '<title>'` shows the expected title.
- NOTES.md records host, build command, output dir, deploy command, domain, DNS records and vault label. Redeploy is one documented command.

## Pitfalls
- SPA fallback to `/index.html` hides real 404s; use it only for SPAs.
- GitHub Pages project sites live under `/<repo>/`; set the generator's `base`/`baseURL` or assets 404.
- Caddy (system user) cannot read files under a `0700` home directory.
- Free tiers limit build minutes, bandwidth and file size (Cloudflare Pages: 25 MiB per file); check the current limits.
- `rsync --delete` from a wrong or empty source wipes the live site; the `test -f` guard above prevents that.
- Leftover `www` vs apex: pick one canonical host and redirect the other.

## Safety
- Publishing and DNS changes are public-facing: ask first, and confirm the content is the user's to publish.
- Deploy tokens by vault label via environment only; never printed, committed, or placed in URLs or argv.
- Inspect the build dir before deploy: no `.env`, keys, private data, or source maps exposing secrets (`grep -rnEi "(api[_-]?key|secret|password)\s*[:=]" dist/ | head`).
- Respect copyright and licenses for images, fonts and text; no deceptive or impersonating sites.
