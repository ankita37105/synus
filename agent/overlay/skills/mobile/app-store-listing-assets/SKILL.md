---
name: app-store-listing-assets
description: "Produce Google Play and App Store listing assets: icons, screenshots, feature graphic, copy, privacy answers. Use before publishing a mobile app."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [app-store, google-play, aso, screenshots, feature-graphic, listing, privacy]
    related_skills: [android-apk-build, react-native-expo-app, pwa-packaging, image-processing-imagemagick, privacy-policy-and-terms-generator]
---

# App store listing assets

Use when an app is close to release and needs a store page: graphics at the exact sizes, listing copy within character limits, and the privacy/data-safety answers. You prepare everything; the user (or you, only with explicit approval) submits.

## Inputs to ask for
- App name, one-sentence value proposition, target audience, 3-5 key features, category, languages.
- Brand colours, logo/icon source, real app screens (running build, Expo web export, or the user's phone screenshots).
- Data the app collects and why, third-party SDKs (analytics, ads, crash reporting), account deletion method, support email, privacy policy URL.

## 1. Specs (check current store docs before finalising; limits change)
| Asset | Google Play | Apple App Store |
|---|---|---|
| App name | 30 chars | 30 chars (+ subtitle 30) |
| Short text | Short description 80 | Promotional text 170 |
| Long text | Full description 4000 | Description 4000, keywords 100 (comma-separated) |
| Icon | 512x512 PNG, 32-bit, under 1 MB | 1024x1024 PNG, no alpha, no rounded corners |
| Feature graphic | 1024x500 JPG/PNG, required | n/a |
| Screenshots | 2-8 per type, 16:9 or 9:16, 320-3840 px side | 6.9" 1320x2868 or 6.7" 1290x2796 (required set), iPad 13" if iPad supported |

## 2. Capture screenshots headlessly
Use Playwright on the web build (Expo web export, PWA, or Capacitor `dist/`):
```bash
uv pip install playwright && python3 -m playwright install chromium   # missing system libs: sudo -n python3 -m playwright install-deps chromium (ask first)
```
```python
from playwright.sync_api import sync_playwright
with sync_playwright() as p:
    b = p.chromium.launch()
    pg = b.new_page(viewport={"width": 430, "height": 932}, device_scale_factor=3)   # 1290x2796
    for i, route in enumerate(["/", "/list", "/detail/1", "/settings"], 1):
        pg.goto(f"http://127.0.0.1:4173{route}"); pg.wait_for_load_state("networkidle")
        pg.screenshot(path=f"raw/{i:02d}.png")
    b.close()
```
Seed realistic demo data first; never show real user data, real emails or vault-backed accounts in screenshots.

## 3. Compose and validate
- Framed screenshots with a caption band: ImageMagick, e.g.
  `convert -size 1290x2796 xc:"#0f172a" \( raw/01.png -resize 1100x \) -gravity south -geometry +0+80 -composite -gravity north -fill white -font DejaVu-Sans-Bold -pointsize 96 -annotate +0+160 "Plan your week in seconds" out/ios-01.png`
- Feature graphic 1024x500: logo + tagline, no tiny text, nothing important in the outer edges.
- iOS icon: flatten alpha: `convert icon.png -background "#0f172a" -alpha remove -alpha off -resize 1024x1024 ios-icon-1024.png`.
- Check every file against the spec table:
```bash
python3 <skill_dir>/scripts/check_listing_assets.py ~/synus/outputs/<slug>/store
```
The script reports dimensions, alpha, file size and copy lengths (from `listing.json`, see its docstring) and exits non-zero on violations.

## 4. Listing copy
Write `listing.json` / `listing.md` per language: name, short description, full description (hook line, 3-5 feature bullets, social proof only if real, call to action), keywords (iOS: no repeats of words already in the name, no competitor brand names), what's new text. Plain, truthful claims; no "best/#1" without evidence, no keyword stuffing.

## 5. Privacy and compliance answers
Draft Play Data safety and Apple App Privacy answers from the app's actual code and SDKs (`grep` dependencies for analytics/ads SDKs). Note content rating questionnaire answers, target age group, and account deletion URL (both stores require in-app or web deletion when accounts exist). Mark this as a draft for the user to verify; it is not legal advice. Use `privacy-policy-and-terms-generator` if no policy exists.

## Deliverable / done
`~/synus/outputs/<slug>/store/` containing `android/` and `ios/` asset folders, `listing.json`, `listing.md`, `privacy-answers.md`, and a `README.md` saying what to upload where. Checker script passes. Captions readable at phone size; screenshots match the current build.

## Pitfalls
- Screenshots of placeholder or broken states get rejected; capture after seeding data and dismissing dev overlays.
- Apple rejects icons with alpha and screenshots with the wrong pixel size; Play rejects feature graphics with alpha in some tooling paths, so export JPG or opaque PNG.
- Mentioning other platforms ("also on Android") in Apple copy can cause rejection.
- Fonts: install free fonts (`sudo -n apt-get install fonts-dejavu fonts-noto`, ask first) or ship a TTF in the project; respect font and image licences.

## Safety
Never submit, publish or change a live store listing without explicit approval; uploading is public and reviews are slow to undo. Store-console logins come from the vault by label and are never printed (SYNUS.md section 5). No fake reviews, fake ratings, fake download counts, or misleading screenshots. Only use images, fonts and brand marks the user has rights to.
