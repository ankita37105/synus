---
name: html5-canvas-game-loop
description: "Build a small browser game with plain HTML5 canvas and JavaScript: fixed-timestep loop, input, collisions, audio, tests, static deploy."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [game-dev, html5, canvas, javascript, game-loop, browser, vite]
    related_skills: [godot-2d-game, game-design-document, game-asset-pipeline, testing, pwa-packaging, vps-deploy-caddy]
---

# HTML5 canvas game loop

Use when the user wants a lightweight browser game (arcade, puzzle, snake/breakout/flappy style, a game jam entry, a mini-game on their site) with no engine and no install for players. For larger games with levels, tilemaps and physics, use `godot-2d-game`; if a framework is wanted, Phaser (MIT) is a fine choice and the same loop rules apply.

## 1. Ask for (once, then use defaults)
- Game idea and core loop in one sentence; win/lose condition.
- Input: keyboard, mouse, touch (default: keyboard + touch).
- Look: shapes/colors, pixel art, or an asset pack (see `game-asset-pipeline`).
- Where it lives: standalone page, embedded in an existing site, itch.io. Publishing is public: ask first.

## 2. Setup
```bash
command -v node npm || echo "need node"   # Node 20+; user-level via nvm or fnm if missing
P=~/synus/projects/<slug>; mkdir -p $P && cd $P && git init
npm create vite@latest . -- --template vanilla-ts   # or vanilla (JS); zero-build alternative: one index.html + main.js
npm install && npm install -D vitest
```
Structure: `src/main.ts` (boot), `src/loop.ts`, `src/input.ts`, `src/game.ts` (pure state + update), `src/render.ts`, `src/audio.ts`, `public/assets/`.

## 3. The loop (fixed timestep, interpolated render)
```ts
const STEP = 1 / 60;               // simulation rate, seconds
let acc = 0, last = performance.now() / 1000;
function frame(nowMs: number) {
  const now = nowMs / 1000;
  acc += Math.min(now - last, 0.25); // clamp: avoids spiral of death after tab switch
  last = now;
  while (acc >= STEP) { update(state, STEP, input); acc -= STEP; }
  render(ctx, state, acc / STEP);    // alpha for interpolation
  requestAnimationFrame(frame);
}
requestAnimationFrame(frame);
```
- `update` is pure game logic (no DOM, no canvas), so it is unit-testable and deterministic with a seeded RNG (e.g. mulberry32).
- Pause on `document.visibilitychange` (hidden) and resume by resetting `last`.

## 4. Canvas and rendering
- HiDPI: set `canvas.width = cssW * devicePixelRatio`, then `ctx.setTransform(dpr, 0, 0, dpr, 0, 0)`.
- Fixed logical resolution (e.g. 320x180) scaled to fit, letterboxed; pixel art: `ctx.imageSmoothingEnabled = false` and CSS `image-rendering: pixelated`.
- Load images with `await img.decode()` before starting; draw from a sprite sheet with `drawImage(img, sx, sy, sw, sh, dx, dy, dw, dh)`. Use integer positions for pixel art.
- Clear once per frame; batch by layer (background, entities, UI). Keep per-frame allocations near zero (reuse objects/arrays) to avoid GC stutter.

## 5. Input, collisions, audio
- Input: track `keydown`/`keyup` into a `Set` of `e.code` values; read it in `update`. Pointer Events (`pointerdown/move/up`) cover mouse and touch; add `touch-action: none` on the canvas. Map keys to actions so controls can be remapped. Gamepad: `navigator.getGamepads()` polled each frame.
- Collisions: AABB for most arcade games, circle-circle for round things; a uniform grid for broad-phase once there are 100+ entities. Resolve per axis (move X, resolve, move Y, resolve) to avoid corner snagging.
- Audio: Web Audio `AudioContext` created or resumed on the first user gesture; decode SFX once with `decodeAudioData`; master/music/SFX gain nodes with a mute toggle saved in `localStorage`.
- Save: high score and settings in `localStorage` under a namespaced key; wrap in try/catch (private mode).

## 6. Test and verify
- Unit tests for `update`/collision/scoring: `npx vitest run`.
- Build: `npm run build` (output `dist/`). Serve: `nohup npx vite preview --host 127.0.0.1 --port 4173 > ~/synus/logs/<slug>-preview.log 2>&1 &`, then `curl -s localhost:4173 | head`.
- Real browser check with Playwright (see `testing`): `npx playwright install chromium` (if system libs are missing, `npx playwright install-deps` needs sudo: ask first). Script: load page, assert no console errors, press keys, wait ~2 s, read state exposed on `window.__game` (debug builds only), save a screenshot to `~/synus/outputs/<slug>/`.
- Performance: in Playwright measure frame times with `performance.now()` deltas over 300 frames; target steady 60 fps on a mid laptop, under ~2 MB initial download.

## 7. Deploy
Static files only: copy `dist/` behind Caddy (`vps-deploy-caddy`, `file_server`) or zip for itch.io (`mkdir -p ~/synus/outputs/<slug> && cd dist && zip -r ~/synus/outputs/<slug>/<slug>-html5.zip .`, or `python3 -m zipfile -c ~/synus/outputs/<slug>/<slug>-html5.zip *` if `zip` is not installed; `index.html` must be at the zip root). Optional installable/offline version: `pwa-packaging`. Ask before anything public.

## 8. Definition of done
- Start screen, play, game over, restart all work; pause on tab switch; controls listed on screen.
- Same game speed at 30, 60 and 144 Hz (fixed timestep); no runaway after a background tab.
- Unit tests pass; Playwright run has zero console errors and a screenshot is saved.
- Works with touch at 375 px wide if mobile was requested.
- Credits for third-party assets in the game and in `CREDITS.md`; NOTES.md with how to run/build; committed.

## Pitfalls
- Using raw `dt` from rAF for physics: tunneling and speed differences across monitors. Use the fixed step.
- Forgetting `devicePixelRatio`: blurry canvas on phones and Retina screens.
- Audio blocked until a gesture; `AudioContext` in "suspended" state forever if never resumed.
- `setInterval` loops, `Math.random` everywhere (non-reproducible bugs), and creating objects every frame.
- Key repeat: use `e.repeat` to ignore auto-repeated `keydown` for "pressed this frame" actions.
- Loading assets from `file://` fails (CORS); always test through a local HTTP server.

## Safety
- No vault secrets in client code; anything shipped to the browser is public. Use labels per SYNUS.md section 5 for deploy credentials.
- Online leaderboards need a backend with validation and rate limits; scores from the client are untrusted. Ask before collecting any player data.
- Ask before publishing or uploading. Only use assets with a license that allows it; no clones of trademarked games' names, art or characters. Not legal advice.
