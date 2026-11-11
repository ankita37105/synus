---
name: pwa-packaging
description: "Make a web app an installable, offline-capable PWA (manifest, service worker, icons), optionally wrapped as an Android TWA. Use for app-like sites."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [pwa, manifest, service-worker, workbox, offline, twa, bubblewrap]
    related_skills: [fullstack-webapp, android-apk-build, vps-deploy-caddy, app-store-listing-assets]
---

# PWA packaging

Use when the user wants "an app" without app stores, or a cheap first step before going native. Installable on Android and desktop Chrome/Edge, and on iOS Safari via Add to Home Screen.

## Inputs to ask for
- Project path and public URL, app name and short name (12 chars or fewer), theme and background colour, icon source (SVG or 1024px PNG).
- Offline needs: app shell only, cached reads, or offline writes (background sync)?
- Also wanted on Google Play? Then add a TWA via Bubblewrap (step 5).

## 1. Requirements
HTTPS (localhost is fine for testing), a `manifest.webmanifest`, a registered service worker, 192px and 512px icons, plus a maskable icon.

## 2. Icons
```bash
uv pip install pillow    # or: pip install --user pillow
python3 <skill_dir>/scripts/make_pwa_icons.py assets/icon.png public/icons --bg "#0f172a"
```
Writes icon-192, icon-512, maskable-512 (logo padded into the safe zone), apple-touch-icon (180) and favicon-32. ImageMagick alternative: `convert icon.png -resize 192x192 icon-192.png`.

## 3. Manifest and head tags
`public/manifest.webmanifest`:
```json
{ "name": "Acme Notes", "short_name": "Notes", "id": "/", "start_url": "/?source=pwa", "scope": "/",
  "display": "standalone", "theme_color": "#0f172a", "background_color": "#0f172a",
  "icons": [ {"src": "/icons/icon-192.png", "sizes": "192x192", "type": "image/png"},
             {"src": "/icons/icon-512.png", "sizes": "512x512", "type": "image/png"},
             {"src": "/icons/maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"} ] }
```
In `<head>`: `<link rel="manifest" href="/manifest.webmanifest">`, `<meta name="theme-color" content="#0f172a">`, `<link rel="apple-touch-icon" href="/icons/apple-touch-icon.png">`, and a viewport meta tag.

## 4. Service worker
- Vite: `npm i -D vite-plugin-pwa`, then `VitePWA({ registerType: 'autoUpdate', manifest: false, workbox: { globPatterns: ['**/*.{js,css,html,svg,png,woff2}'] } })`.
- Next.js: `@serwist/next`. Plain static sites: `npx workbox-cli wizard` then `npx workbox-cli generateSW`.
- Strategy: precache the app shell; `NetworkFirst` for HTML and API GETs; `StaleWhileRevalidate` for images and fonts. Never cache POSTs or authenticated per-user responses.
- Provide an offline fallback page and an "update available, reload" prompt.
- Serve `sw.js` with `Cache-Control: no-cache`. Caddy: `@sw path /sw.js` and `header @sw Cache-Control no-cache`.

## 5. Optional: Google Play via TWA
```bash
npm i -g @bubblewrap/cli           # npm prefix in ~; needs JDK 17 + Android SDK (see android-apk-build)
bubblewrap init --manifest https://<host>/manifest.webmanifest
bubblewrap build                    # signed APK + AAB
bubblewrap fingerprint list         # SHA-256 for Digital Asset Links
```
Serve `https://<host>/.well-known/assetlinks.json` with that fingerprint, or the app shows a browser URL bar. With Play App Signing, add Play's fingerprint as well. Handle the keystore exactly as in `android-apk-build`.

## Quality bar / done
- Manifest served with `application/manifest+json`, parses, and has the required icons (`curl -sI https://<host>/manifest.webmanifest`).
- Service worker registered and controlling the page; an offline reload shows the app or the fallback page (check with Playwright: `context.set_offline(True)` then reload).
- Maskable icon not cropped (preview at maskable.app or inspect the padding).
- Install prompt available in Chromium (DevTools Application panel, or `npx lighthouse <url> --chrome-flags="--headless"` for performance and best practices; recent Lighthouse versions dropped the PWA category).
- An update deploy is picked up (test the second visit, not just the first install). HTTPS verified from outside.

## Pitfalls
- SW scope: `sw.js` must live at the root (or send `Service-Worker-Allowed`) to control `/`.
- Stale deploys: hashed asset names plus `skipWaiting` or an update prompt.
- iOS: no install prompt, Web Push only for installed apps (iOS 16.4+), storage may be evicted; tell the user.

## Safety
Never cache private user data in shared caches. Ask before submitting to Google Play or publishing `assetlinks.json` on a domain the user has not confirmed they control. Push notifications need explicit opt-in; no spam.
