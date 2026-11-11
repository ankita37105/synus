# Workflow: mobile game from idea to APK

**Purpose:** turn a game idea into a playable web build, a signed Android APK, and store-ready listing assets.
**Skills:** game-design-document, mobile-game-dev, html5-canvas-game-loop (or godot-2d-game), game-asset-pipeline, image-processing-imagemagick, svg-logo-and-icon-creation, testing, android-apk-build, pwa-packaging, app-store-listing-assets, multi-server-delegation, progress-reporting.
**Trigger:** on demand.

## Inputs
Game idea and genre; core loop in one sentence; controls (touch only); art style; target devices; package id (e.g. `com.name.game`); monetization (none by default); Play Store intent. Defaults: 2D, portrait, offline, no ads, no accounts.

## Steps
1. **Design**: `~/synus/projects/<slug>/GDD.md` via `game-design-document`: core loop, win/lose, 3 levels or an endless mode, scope cut list. Keep it small enough to finish.
2. **Prototype**: build the loop with `mobile-game-dev` (Phaser/Vite) with placeholder art. Playtest headless with a Playwright script that starts, scores and loses. Commit.
3. **Assets**: create sprites, icons and sounds with `game-asset-pipeline`, `svg-logo-and-icon-creation` and `image-processing-imagemagick`. Use only assets you made or that are properly licensed; record licenses in `ASSETS.md`.
4. **Polish**: touch targets of at least 48px, pause, mute, local high score, 60 fps check, tests for scoring and state logic.
5. **Web build**: deploy a playable web version (`vps-deploy-caddy`) so the user can try it on their phone before the APK. `pwa-packaging` is the fallback if no APK is wanted.
6. **APK**: build with `android-apk-build`. Gradle is heavy: if this server has under 4 GB free RAM or another server exists, delegate the build with `synus-delegate` (see `multi-server-heavy-build.md`). Generate the keystore with the skill's script; keep it out of git.
7. **Install test**: verify package, version and min SDK (`aapt dump badging`) and signature (`apksigner verify`). Provide the file for sideloading.
8. **Listing**: icon, feature graphic, screenshots and description with `app-store-listing-assets`; run its asset checker.

## Checkpoints (stop and ask)
- Before installing system packages (JDK, Android SDK) with sudo.
- Before publishing to any store, uploading the APK publicly, or paying a developer account fee.
- Before using third-party copyrighted art, music or names.
- Before enabling ads, analytics, or anything that collects user data (needs a privacy policy).

## Definition of done
Playable web build URL; signed APK in `~/synus/outputs/<slug>/`; keystore location known and the user told to back it up (no keystore means no app updates); listing assets pass the checker; GDD.md, ASSETS.md, NOTES.md present.

## Report
Result first: APK path, size, package id, version; web demo URL; how it was verified; keystore path (never the password) and the backup warning; what is left for store submission (account, privacy policy URL, content rating).
