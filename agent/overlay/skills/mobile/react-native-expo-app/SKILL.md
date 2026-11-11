---
name: react-native-expo-app
description: "Build a cross-platform React Native app with Expo (TypeScript, Expo Router) and produce Android/iOS builds. Use for native mobile apps."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [react-native, expo, mobile, ios, android, typescript, eas]
    related_skills: [android-apk-build, app-store-listing-assets, api-backend, testing]
---

# React Native app with Expo

Use when the user wants a real native app (both platforms, native UI, push notifications, camera, offline storage). For a wrapped website use `android-apk-build`; for browser-installable use `pwa-packaging`.

## Inputs to ask for
- Purpose, 3-7 user stories, screens, data source (existing API, or a new one via `api-backend`).
- Targets: Android only, or iOS too? iOS release builds need a Mac or EAS cloud builds plus a paid Apple Developer account; say so early.
- App name, bundle id / package (`com.acme.app`, permanent once published), brand colour, icon.

## 1. Scaffold
```bash
cd ~/synus/projects && npx create-expo-app@latest <slug> --template default   # TypeScript + Expo Router
cd <slug> && { [ -d .git ] || git init -q; } && git add -A && { git commit -qm "scaffold" || true; }   # create-expo-app usually inits git already
```
Set `name`, `slug`, `version`, `icon`, `splash`, `android.package`, `ios.bundleIdentifier` in `app.json`.

## 2. Build the app
- Routing: file-based in `app/` (Expo Router); tabs in `app/(tabs)/_layout.tsx`.
- Data: `@tanstack/react-query` for server data; `expo-sqlite` or `@react-native-async-storage/async-storage` for local data; `zustand` for small client state.
- Native features via Expo modules: `npx expo install expo-camera expo-notifications expo-secure-store`. Always `npx expo install`, not `npm install`, so versions match the SDK.
- Tokens on device go in `expo-secure-store`, never AsyncStorage. API base URL via `EXPO_PUBLIC_API_URL` in `.env`; `EXPO_PUBLIC_*` values are bundled into the app, so never put secrets there.
- Every screen: loading, empty and error states; safe areas (`react-native-safe-area-context`); check narrow (360dp) widths.

## 3. Check it on a headless VPS
```bash
npx expo install --check                             # dependency versions match the SDK
npx tsc --noEmit && npx expo lint
npx expo export --platform web --output-dir dist     # smoke-test that screens bundle and render
npx jest --ci                                        # jest-expo preset + @testing-library/react-native
```
For the user's phone: run `npx expo start --tunnel` in the background (log to `~/synus/logs/<slug>-expo.log`) and share the Expo Go URL/QR. The tunnel is public while it runs; stop it when the session ends.

## 4. Builds
Local Android (no Expo account needed):
```bash
npx expo prebuild --platform android --clean
cd android && ./gradlew assembleRelease bundleRelease --no-daemon > ~/synus/logs/<slug>-gradle.log 2>&1
```
Needs the JDK, Android SDK and keystore signing from `android-apk-build` (passwords via env vars, keystore never committed).

EAS cloud (Android + iOS): install `eas-cli` with an npm prefix in `~`, run `eas build:configure`, then `eas build -p android --profile preview` (APK) or `--profile production` (AAB). Needs an Expo access token saved in the vault (e.g. label `expo`) and passed as the `EXPO_TOKEN` env var. The free tier has a monthly build quota and queues; mention it before relying on EAS, and ask before any paid plan.

## Quality bar / done
- `tsc`, lint and jest pass; `expo install --check` clean; `expo export` succeeds.
- Signed release APK/AAB in `~/synus/outputs/<slug>/` (versioned file names), or the EAS build URL reported.
- Honest testing claim: say whether it ran on a real device/emulator, or only web export plus unit tests.
- README covers dev run, build commands, bundle id and version shipped; NOTES.md records decisions.

## Pitfalls
- Mixed `npm install` versions break native modules; use `npx expo install` and `npx expo-doctor`.
- `prebuild --clean` overwrites manual edits in `android/` and `ios/`; put native changes in config plugins.
- `localhost` on a phone is the phone: point the app at the VPS HTTPS URL or the tunnel.
- Stores need an increasing `android.versionCode` / `ios.buildNumber`, not just `version` (or EAS `autoIncrement`).

## Safety
Expo, Apple and Google credentials come from the vault by label and are never printed, logged or committed (SYNUS.md section 5). Ask before store submissions (`eas submit`), paid EAS plans, developer-account fees, or sending push notifications to real users. Collect only the personal data the app needs, and ship a privacy policy if it collects any.
