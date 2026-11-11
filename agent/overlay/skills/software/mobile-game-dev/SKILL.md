---
name: mobile-game-dev
description: "Build a 2D mobile game with web tech (Phaser/Vite) and package it as an Android APK via Capacitor."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [game, phaser, capacitor, android, apk, html5]
    related_skills: [fullstack-webapp, testing, vps-deploy-caddy]
---

# Mobile game with web tech, shipped as APK

Path: Phaser 3 (game) + Vite + TypeScript, wrapped by Capacitor, built with Gradle. First deliver a playable web build on the VPS, then the APK.

## 1. Design the game on one page
Write `GAME.md`: core loop (what the player does every 5 seconds), win/lose, controls (touch only: tap, drag, swipe), session length (30-120 s rounds), progression, art style (use simple generated shapes or CC0 assets; record licenses in `ASSETS.md`). Cut scope hard: one mechanic done well.

## 2. Scaffold
```bash
cd ~/synus/projects && npm create vite@latest <slug> -- --template vanilla-ts && cd <slug>
npm i phaser && git init
```
Structure: `src/scenes/{Boot,Menu,Game,GameOver}.ts`, `src/config.ts`, `public/assets/`.
Phaser config: `scale: { mode: Phaser.Scale.FIT, autoCenter: Phaser.Scale.CENTER_BOTH }`, design resolution 360x640 portrait (or 640x360 landscape), `input.touch`, `pixelArt: true` if pixel art.

## 3. Build checklist
- Fixed-timestep physics, no frame-rate dependent movement (use `delta`).
- Touch targets at least 48 px. Pause on `visibilitychange`/Android back button.
- Persist high score in `localStorage`.
- Audio starts only after first user tap (browser autoplay rules); mute toggle.
- Asset budget: total under ~10 MB; compress PNG (`pngquant`), audio to ogg/mp3.
- Test web build on mobile viewport with Playwright (`device: 'Pixel 7'`) and take a screenshot to check layout.

## 4. Web build live
`npm run build` then serve `dist/` with Caddy (`vps-deploy-caddy`). Give the user the URL; they can playtest on a phone before the APK.

## 5. Android APK
Prereqs (check, do not assume): JDK 17 (`java -version`), Android command-line tools, `ANDROID_HOME`. If missing, install to `~/android-sdk` without root:
```bash
mkdir -p ~/android-sdk/cmdline-tools && cd ~/android-sdk/cmdline-tools
# download the "commandlinetools-linux" zip from developer.android.com/studio#command-tools, unzip, rename dir to "latest"
export ANDROID_HOME=~/android-sdk PATH=$PATH:~/android-sdk/cmdline-tools/latest/bin
yes | sdkmanager --licenses && sdkmanager "platform-tools" "platforms;android-34" "build-tools;34.0.0"
```
Then:
```bash
npm i @capacitor/core @capacitor/cli @capacitor/android
npx cap init "<Game Name>" com.<owner>.<slug> --web-dir dist
npm run build && npx cap add android && npx cap sync android
cd android && ./gradlew assembleDebug      # APK: app/build/outputs/apk/debug/app-debug.apk
```
Release APK needs a keystore: generate with `keytool -genkeypair -v -keystore ~/.synus/secrets/<slug>.jks -alias <slug> -keyalg RSA -keysize 2048 -validity 10000`, and keep the password out of logs and git (ask the user to approve creating a signing key; they must back it up). Build with `./gradlew assembleRelease` and sign (`apksigner`). For Play Store use an AAB (`bundleRelease`).
Set orientation and fullscreen in `android/app/src/main/AndroidManifest.xml` (`android:screenOrientation="portrait"`) and app icon via `@capacitor/assets`.

Gradle builds are long: run them in the background with output to `~/synus/logs/<slug>-gradle.log` and poll.

## 6. Deliver
Copy the APK to `~/synus/outputs/<slug>/<slug>-v<ver>.apk` with `sha256sum`. Tell the user: debug APK is for testing (enable "install unknown apps"), and release/Play Store needs a signed build plus a store account they own. Do not claim the APK was tested on a device unless it was (an emulator is usually unavailable on a VPS).
