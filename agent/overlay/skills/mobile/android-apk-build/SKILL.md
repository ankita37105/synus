---
name: android-apk-build
description: "Build and sign an Android APK/AAB from a web app with Capacitor and Gradle on headless Linux. Use when the user wants an installable Android build."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [android, apk, aab, capacitor, gradle, signing, keystore]
    related_skills: [mobile-game-dev, pwa-packaging, react-native-expo-app, app-store-listing-assets]
---

# Android APK build (Capacitor + Gradle, headless)

Use when a web app (Vite/React/Vue/Phaser/plain HTML) must ship as an Android APK for sideloading or an AAB for Google Play. For a native React Native app use `react-native-expo-app`; for "just installable from the browser" use `pwa-packaging`.

## Inputs to ask for
- App name, application id (reverse domain, e.g. `com.acme.notes`; permanent once published), version name/code.
- Debug APK (testing) or signed release (APK sideload / AAB for Play)?
- Icon (512px PNG or SVG) and splash colour; required permissions (camera, location...). Ask only what you cannot default.

## 1. Toolchain (no Android Studio needed)
```bash
command -v java node npm unzip; java -version 2>&1 | head -1   # need JDK 17 (Capacitor 6) or 21 (Capacitor 7)
sudo -n apt-get install -y openjdk-21-jdk-headless unzip       # ask first; rootless: download a Temurin tarball to ~/opt/jdk
export ANDROID_HOME=$HOME/android-sdk
mkdir -p $ANDROID_HOME/cmdline-tools && cd /tmp
curl -fLo cmdtools.zip https://dl.google.com/android/repository/commandlinetools-linux-11076708_latest.zip
unzip -q cmdtools.zip -d $ANDROID_HOME/cmdline-tools && mv $ANDROID_HOME/cmdline-tools/cmdline-tools $ANDROID_HOME/cmdline-tools/latest
export PATH=$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/platform-tools:$PATH
yes | sdkmanager --licenses >/dev/null
sdkmanager "platform-tools" "platforms;android-35" "build-tools;35.0.0"
```
Persist `ANDROID_HOME`/`PATH` in `~/.profile`. Accepting SDK licences is required by Google's terms; mention it in the summary. SDK is ~1.5 GB; check `df -h ~` first. Gradle needs RAM: on a VPS under 2 GB add `org.gradle.jvmargs=-Xmx1536m` to `android/gradle.properties` and consider a swap file (ask: needs sudo).

## 2. Wrap the web app
```bash
cd ~/synus/projects/<slug>
npm install @capacitor/core && npm install -D @capacitor/cli @capacitor/android @capacitor/assets
npx cap init "<App Name>" <app.id> --web-dir dist      # dist/ for Vite, build/ for CRA, out/ for Next export
npm run build && npx cap add android && npx cap sync android
```
- Next.js: set `output: 'export'` (no server routes) or point Capacitor at a hosted URL via `server.url` (then it is a web wrapper; Play may reject thin wrappers).
- Icons/splash: put `assets/icon.png` (1024px) and `assets/splash.png` (2732px) then `npx @capacitor/assets generate --android`.
- Permissions go in `android/app/src/main/AndroidManifest.xml`; request only what is used.
- Version: `versionCode` (integer, must increase every upload) and `versionName` in `android/app/build.gradle`.

## 3. Debug build
```bash
cd android && ./gradlew assembleDebug --no-daemon > ~/synus/logs/<slug>-gradle.log 2>&1; tail -5 ~/synus/logs/<slug>-gradle.log
ls -lh app/build/outputs/apk/debug/app-debug.apk
```
Run long builds in the background with the log (first build downloads Gradle deps, 5-15 min).

## 4. Release signing
Generate the keystore once; it is the app's identity forever. Losing it means no updates on Play (unless Play App Signing is enrolled).
```bash
mkdir -p ~/.synus/keystores && chmod 700 ~/.synus/keystores
python3 <skill_dir>/scripts/gen_keystore_pass.py > ~/.synus/keystores/<slug>.pass && chmod 600 ~/.synus/keystores/<slug>.pass
keytool -genkeypair -v -keystore ~/.synus/keystores/<slug>.jks -alias <slug> -keyalg RSA -keysize 4096 -validity 10000 \
  -storepass:file ~/.synus/keystores/<slug>.pass -keypass:file ~/.synus/keystores/<slug>.pass -dname "CN=<App Name>"
```
Do not put the password on the command line. Wire signing via env vars in `android/app/build.gradle`:
```groovy
signingConfigs { release {
  storeFile file(System.getenv("SYNUS_KEYSTORE") ?: "missing.jks")
  storePassword System.getenv("SYNUS_KEYSTORE_PASS"); keyAlias System.getenv("SYNUS_KEY_ALIAS"); keyPassword System.getenv("SYNUS_KEYSTORE_PASS")
} }
buildTypes { release { signingConfig signingConfigs.release; minifyEnabled false } }
```
```bash
export SYNUS_KEYSTORE=~/.synus/keystores/<slug>.jks SYNUS_KEY_ALIAS=<slug>
SYNUS_KEYSTORE_PASS="$(cat ~/.synus/keystores/<slug>.pass)" ./gradlew assembleRelease bundleRelease --no-daemon >> ~/synus/logs/<slug>-gradle.log 2>&1
$ANDROID_HOME/build-tools/35.0.0/apksigner verify --print-certs app/build/outputs/apk/release/app-release.apk | head -3
```
Tell the user to back up the `.jks` and `.pass` off the server (download, store in a password manager). Never commit them; add `*.jks`, `*.keystore` to `.gitignore`.

## 5. Deliver
Copy APK/AAB to `~/synus/outputs/<slug>/` with version in the name (`<slug>-1.0.0-release.apk`). Write `sha256sum` alongside. Record app id, versionCode, keystore path (not password) in NOTES.md.

## Quality bar / done
- `./gradlew assemble*` exits 0; `apksigner verify` passes for release; `$ANDROID_HOME/build-tools/35.0.0/aapt2 dump badging <apk> | head -3` shows the right package and version.
- App launches: if `adb`/emulator is unavailable (usual on a VPS), say so and ask the user to sideload and confirm; do not claim it was tested on a device.
- No blank white screen: correct `webDir`, relative asset paths (`base: './'` in Vite).
- targetSdk meets the current Play requirement (35 as of 2026).

## Pitfalls
- Wrong JDK version is the #1 Gradle error; match Capacitor's requirement.
- `cap sync` after every web build, or the APK ships stale assets.
- HTTP API calls blocked by cleartext policy: use HTTPS.
- OOM-killed Gradle shows as "Daemon disappeared": add swap / lower `-Xmx`, use `--no-daemon`.

## Safety
Keystore passwords and Play credentials are secrets: never print, log or commit them (SYNUS.md section 5). Ask before uploading to Google Play or any public store, paying the Play developer fee, or deleting/regenerating an existing keystore. Only package apps the user has rights to; no repackaging other people's APKs.
