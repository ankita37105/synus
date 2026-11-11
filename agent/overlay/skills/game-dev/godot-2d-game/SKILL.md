---
name: godot-2d-game
description: "Build, test and export a 2D game with Godot 4 headless on the VPS (web, Linux, Windows builds). Use for platformers, top-down, puzzle games."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [game-dev, godot, gdscript, 2d, export, html5, headless]
    related_skills: [game-design-document, game-asset-pipeline, html5-canvas-game-loop, mobile-game-dev, android-apk-build, vps-deploy-caddy]
---

# Godot 2D game

Use when the user wants a real 2D game (platformer, top-down shooter, puzzle, idle, arcade) built with a proper engine and shipped as a playable web build or desktop download. For a tiny single-file browser toy, prefer `html5-canvas-game-loop`. For a phone APK, combine with `android-apk-build`.

The VPS has no screen: you write scenes and scripts as text, run Godot with `--headless`, and verify through logs, automated tests and exported web builds the user can open.

## 1. Ask for (once, then use defaults)
- Genre, core loop in one sentence, target platforms (default: Web + Linux + Windows).
- Art direction: placeholder shapes, a free asset pack (see `game-asset-pipeline`), or user-supplied art.
- Controls (keyboard, gamepad, touch), target resolution (default 640x360 pixel art or 1280x720), session length.
- Whether a GDD exists; if the idea is vague, run `game-design-document` first (keep it short).
- Where it should be published (itch.io, own domain, just a zip). Publishing is public: ask first.

## 2. Install Godot (user-level, free, MIT-licensed)
```bash
command -v godot || ls ~/.local/bin/godot 2>/dev/null
V=4.3-stable   # check https://github.com/godotengine/godot/releases for the current stable and use it
mkdir -p ~/.local/opt/godot ~/.local/bin && cd ~/.local/opt/godot
curl -fLO https://github.com/godotengine/godot/releases/download/$V/Godot_v${V}_linux.x86_64.zip
curl -fLO https://github.com/godotengine/godot/releases/download/$V/SHA512-SUMS.txt
grep "Godot_v${V}_linux.x86_64.zip" SHA512-SUMS.txt | sha512sum -c -
python3 -m zipfile -e Godot_v${V}_linux.x86_64.zip . && chmod +x Godot_v${V}_linux.x86_64
ln -sf "$PWD/Godot_v${V}_linux.x86_64" ~/.local/bin/godot && godot --version
# Export templates (large; needed for any export). Must be the same version as the binary.
curl -fLO https://github.com/godotengine/godot/releases/download/$V/Godot_v${V}_export_templates.tpz
T=~/.local/share/godot/export_templates/${V/-/.}; mkdir -p "$T"
python3 -m zipfile -e Godot_v${V}_export_templates.tpz /tmp/gdt && mv /tmp/gdt/templates/* "$T"/ && rm -rf /tmp/gdt
```
Only download from the official GitHub releases (or godotengine.org). Check disk space first (`df -h ~`). The templates folder name is the version with a dot (`4.3.stable`).

## 3. Project setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P && cd $P && git init
mkdir -p scenes scripts assets/{sprites,audio,fonts} tests build
```
Write `project.godot` by hand (minimal, Godot 4):
```ini
config_version=5
[application]
config/name="<Game Name>"
run/main_scene="res://scenes/main.tscn"
config/features=PackedStringArray("4.3", "GL Compatibility")
[display]
window/size/viewport_width=640
window/size/viewport_height=360
window/stretch/mode="viewport"
[rendering]
renderer/rendering_method="gl_compatibility"
textures/canvas_textures/default_texture_filter=0
```
- Use the **Compatibility** renderer: required for web export and runs on weak hardware.
- `default_texture_filter=0` (nearest) for pixel art; drop it for smooth art.
- `.gitignore`: `.godot/`, `build/`, `*.tmp`. Then run `godot --headless --path . --import` once (builds the import cache; rerun after adding assets).

## 4. Build order
1. **Input map** in `project.godot` (`[input]` section) or at startup in an autoload with `InputMap.add_action` / `InputMap.action_add_event`; never hard-code keycodes in gameplay scripts.
2. **Player scene**: `CharacterBody2D` + `CollisionShape2D` + `Sprite2D`/`AnimatedSprite2D`. Movement in `_physics_process(delta)` with the `velocity` property and `move_and_slide()`. Platformer feel: gravity, coyote time (~0.1 s), jump buffer (~0.1 s), variable jump height.
3. **Level**: `TileMapLayer` (4.3+) with a TileSet and physics layer; or a few `StaticBody2D` blocks to start.
4. **Game state** autoload (`scripts/game.gd`, registered under `[autoload]`): score, lives, current level, `save()`/`load()` with `FileAccess` + `JSON` to `user://save.json`.
5. **Loop**: main menu -> play -> win/lose -> retry. Pause with `get_tree().paused = true` and `process_mode = PROCESS_MODE_ALWAYS` on the pause menu.
6. **Juice last**: screen shake via `Camera2D.offset`, hit-stop, particles (`CPUParticles2D` is safest on web), sound via `AudioStreamPlayer` on Music/SFX buses with volume settings.
7. Scenes are text (`.tscn`). Keep them small and composed; after every edit, re-open headless to catch parse errors:
   `godot --headless --path . --quit 2>&1 | grep -Ei "error|parse|failed" || echo OK`

## 5. Test headless
- Smoke run: `timeout 30 godot --headless --path . --quit-after 600 2>&1 | tee ~/synus/logs/<slug>-smoke.log` (600 frames; look for `ERROR:` / `SCRIPT ERROR:`).
- Logic tests without an addon, as a `SceneTree` script:
  ```gdscript
  # tests/run_tests.gd   run: godot --headless --path . -s res://tests/run_tests.gd
  extends SceneTree
  func _init():
      var ok := true
      var rules = load("res://scripts/score_rules.gd").new()
      ok = ok and rules.points_for(3) == 300
      print("TESTS ", "PASS" if ok else "FAIL")
      quit(0 if ok else 1)
  ```
  For larger suites use GUT (MIT, GitHub `bitwes/Gut`, copied into `addons/gut`): `godot --headless --path . -s addons/gut/gut_cmdln.gd -gdir=res://tests -gexit`.
- Keep rules (scoring, damage, progression) in plain scripts that do not need the scene tree, so they are testable.

## 6. Export
Create `export_presets.cfg` (preset names must match the commands). Minimal web preset:
```ini
[preset.0]
name="Web"
platform="Web"
runnable=true
export_path="build/web/index.html"
[preset.0.options]
variant/thread_support=false
```
Add `Linux` (platform `Linux`, path `build/linux/<slug>.x86_64`) and `Windows Desktop` (path `build/windows/<slug>.exe`) presets the same way. Then:
```bash
mkdir -p build/web build/linux build/windows
godot --headless --path . --export-release "Web" build/web/index.html
godot --headless --path . --export-release "Linux" build/linux/<slug>.x86_64
godot --headless --path . --export-release "Windows Desktop" build/windows/<slug>.exe
```
- `thread_support=false` lets the web build run without cross-origin isolation. With threads on, the server must send `Cross-Origin-Opener-Policy: same-origin` and `Cross-Origin-Embedder-Policy: require-corp`.
- Preview on the VPS: `cd build/web && nohup python3 -m http.server 8060 --bind 127.0.0.1 > ~/synus/logs/<slug>-web.log 2>&1 &`, then `curl -sI localhost:8060/index.html` and `curl -sI localhost:8060/index.wasm` / `index.pck` (all 200). Expose only through Caddy (`vps-deploy-caddy`) and ask before making it public.
- Deliverables: `mkdir -p ~/synus/outputs/<slug> && cd build/web && zip -r ~/synus/outputs/<slug>/<slug>-web.zip .` (no `zip` installed: `python3 -m zipfile -c ~/synus/outputs/<slug>/<slug>-web.zip *`). `index.html` must be at the zip root; itch.io accepts that zip as an HTML5 upload. Uploading with `butler` needs the user's itch.io API key from the vault (by label) and is a public action: ask first.

## 7. Definition of done
- Headless open and smoke run show no `ERROR`/`SCRIPT ERROR` lines; test script exits 0.
- Full loop works: menu, play, win and lose, retry, pause; save survives restart.
- Web build loads over HTTP (index.html, .wasm, .pck all 200) and the user has a link or zip; desktop builds exported if asked.
- `assets/CREDITS.md` lists every third-party asset with its license (see `game-asset-pipeline`).
- NOTES.md: Godot version, how to run, export commands, controls, known issues. Committed to git.

## Pitfalls
- Binary and export template versions must match exactly, or export fails with "No export template found".
- Forward+/Mobile renderers do not export to web; use Compatibility.
- Godot 3 tutorials (`KinematicBody2D`, `move_and_slide(velocity)`, `yield`, `TileMap` node) are wrong for Godot 4 (`CharacterBody2D`, `velocity` property, `await`, `TileMapLayer`).
- A hand-edited `.tscn` with a bad `ext_resource` id or wrong `load_steps` breaks the scene; keep scenes in git and revert if the headless open reports errors.
- Web audio starts only after a user gesture; add a "click to start" screen.
- Movement in `_process` instead of `_physics_process` is frame-rate dependent.
- Large WAV/PNG files bloat the web download; use OGG for music and small textures.

## Safety
- Never print vault secrets (itch.io or store keys); use labels and the rules in SYNUS.md section 5.
- Ask before publishing builds, creating store pages, or anything costly (store fees, paid assets).
- Only use assets the user has rights to; no ripped sprites, music or trademarked characters from other games. Fan games of commercial IP are a legal risk for the user: say so and prefer originals.
- No hidden data collection in games; if analytics are added, tell the user and the players. Not legal advice on licensing, age ratings or store rules.
