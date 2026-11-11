---
name: game-asset-pipeline
description: "Source free game art, audio and fonts with clear licenses, process them (sprite sheets, audio, fonts), and keep a license ledger and credits."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [game-dev, assets, sprites, audio, licenses, cc0, credits, imagemagick]
    related_skills: [godot-2d-game, html5-canvas-game-loop, game-design-document, image-processing-imagemagick, video-edit-with-ffmpeg, svg-logo-and-icon-creation]
---

# Game asset pipeline

Use when a game needs art, sound, music or fonts and the user has no artist, or when existing assets need to be organized, converted and credited. Every asset must have a known source and a license that allows the intended use. Not legal advice: for commercial releases with unclear licenses, recommend the user confirm with the author or a professional.

## 1. Ask for (once)
- Commercial or free release (decides whether NC licenses are acceptable; default: assume commercial, CC0/CC-BY/OFL only).
- Style: pixel art (tile size 16/32 px), vector/flat, hand-drawn; palette limits; target resolution.
- Asset list from the GDD (`game-design-document`) or the build: sprites, tiles, UI, SFX, music, fonts.
- Whether credits must be shown in-game, and whether user-supplied art exists.

## 2. Free sources (check each asset's own license page; it overrides the site default)
- **Kenney** (kenney.nl): large CC0 packs for 2D/3D, UI, audio. Safe default.
- **OpenGameArt.org**: mixed licenses per asset (CC0, CC-BY, CC-BY-SA, GPL). Read each page.
- **itch.io free assets**: licenses vary and are often custom text ("free for commercial, no resale"). Save the license text.
- **Freesound.org**: SFX under CC0/CC-BY/CC-BY-NC per sound; downloading needs a free account (vault label, ask first).
- **Google Fonts / Font Squirrel**: mostly SIL OFL fonts; ship the OFL text with the font.
- **Game-icons.net**: CC-BY 3.0 icons (attribution required).
- **Make your own, free tools**: sfxr-style SFX with `jsfxr` (web) or generated in Python (see 4.3), pixel art with LibreSprite/Pixelorama, vectors with Inkscape (CLI: `inkscape in.svg -o out.png -w 64`), music with LMMS. Simple shapes and SVGs written by you (`svg-logo-and-icon-creation`) are fine placeholders.
- AI-generated assets: only if the user wants them; record the tool and its terms in the ledger, and note that copyright status of AI output is unsettled in many countries.

Download only from the original author's page, into a fresh directory, and never run executables from asset packs.
```bash
P=~/synus/projects/<slug>; mkdir -p $P/assets/{_incoming,sprites,tiles,ui,audio/sfx,audio/music,fonts}
cd $P/assets/_incoming && curl -fL -o pack.zip "<direct url>" && python3 -m zipfile -l pack.zip | head
python3 -m zipfile -e pack.zip pack/ && find pack -type f | grep -viE '\.(png|ogg|wav|mp3|ttf|otf|txt|md|svg|json|xml)$'   # anything listed here: inspect, do not execute
```

## 3. License ledger (required)
Keep `assets/LICENSES.csv` with columns `path,title,author,source_url,license,modified,notes`; a row can cover a whole pack with a path ending in `/`. Copy each pack's license file next to it (`sprites/kenney-platformer/License.txt`). Then run the bundled checker:
```bash
python3 <skill_dir>/scripts/asset_ledger.py $P/assets --init          # first run: appends unlisted files to fill in
python3 <skill_dir>/scripts/asset_ledger.py $P/assets --commercial    # fails on unlisted assets, NC licenses, ND+modified, missing author/source
```
It writes `assets/CREDITS.md`; show its contents on a credits screen and in the store/itch page. Rerun after every asset change; exit code 1 means fix before shipping.

License quick guide: CC0 = no conditions. CC-BY = credit the author. CC-BY-SA = credit, and modified versions of that asset must stay CC-BY-SA. NC = no commercial use. ND = no modified versions (recoloring and cropping count). GPL art in a closed game is a gray area: avoid unless the game is GPL too. OFL fonts: may be embedded; do not sell the font alone or reuse a Reserved Font Name for a modified font.

## 4. Processing (apt `imagemagick ffmpeg optipng`, ask before sudo apt; Pillow in a venv: `(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q pillow`, since Ubuntu 24.04 blocks system-wide pip)
Ubuntu 24.04 ships ImageMagick 6: the commands are `montage` and `convert`. On ImageMagick 7 prefix them with `magick` (`magick montage ...`, `magick in.png ...`).
1. **Sprites / sheets**: keep sources (`.aseprite`, `.svg`, `.psd`) in `assets/src/`, exported PNGs in the game folders. Pack frames into a grid sheet:
   `montage frames/run_*.png -tile 8x -geometry +0+0 -background none sprites/player_run.png`
   Split a sheet: `convert sheet.png -crop 32x32 +repage frames/f_%02d.png`. Nearest-neighbor scaling only for pixel art: `convert in.png -filter point -resize 400% out.png`. Lossless optimize: `optipng -o2 sprites/*.png`.
2. **Tiles**: consistent tile size; add 1-2 px extruded padding if you see seams (`convert in.png -bordercolor none -border 1 out.png`, or engine-side margin settings). Tilemap editors: Tiled (`.tmx`, GPL tool, output is yours) or LDtk (MIT).
3. **Audio**: SFX as short mono 44.1 kHz OGG, music as stereo OGG ~128-160 kbps; normalize loudness:
   `ffmpeg -i in.wav -af loudnorm=I=-16:TP=-1.5:LRA=11 -ac 1 -ar 44100 -c:a libvorbis -q:a 4 sfx/jump.ogg`
   Trim silence: add `silenceremove=start_periods=1:start_threshold=-50dB` to `-af`. Loop points: export seamless loops, test by concatenating twice. Simple SFX can be generated with Python stdlib `wave` + `math` (square/sine beeps, noise bursts), license `generated`.
4. **Fonts**: keep the `.ttf`/`.otf` plus `OFL.txt`; for pixel fonts use the exact pixel size multiple to stay crisp.
5. **Naming**: lowercase-hyphen or snake_case, no spaces, descriptive (`enemy_slime_idle.png`), consistent across code and files. Commit sources and outputs; for large binaries consider Git LFS (`git lfs track "*.psd"`) if the remote supports it.
6. **Budget**: report total size (`du -sh assets/*`); web games target a few MB. Use texture atlases in the engine (Godot: AtlasTexture/SpriteFrames; canvas: one sheet per entity group).

## 5. Definition of done
- Every file in `assets/` is covered by `LICENSES.csv` and `asset_ledger.py` exits 0 (with `--commercial` for commercial releases).
- License texts for each pack are saved next to it; `CREDITS.md` generated and shown in-game when any license needs attribution.
- Assets are in the game folders in the formats the engine expects, optimized, and named consistently; sources kept in `assets/src/`.
- `_incoming/` cleaned of raw downloads that are not used (ask before deleting anything the user supplied).

## Pitfalls
- Site-wide "free assets" labels: the individual asset's license wins. "Free" does not mean CC0.
- Mixed licenses inside one pack (one CC-BY-NC sound inside a CC0 pack).
- Losing provenance: no record of where a file came from means you cannot ship it safely. Log it at download time.
- Bilinear scaling of pixel art (blurry), JPEG for sprites (artifacts, no alpha), WAV music (huge).
- Ripping sprites, music or fonts from commercial games, or "fan" assets of trademarked characters: not allowed for release.

## Safety
- Never print vault secrets; site logins (Freesound, itch.io) by label only per SYNUS.md section 5, and ask before logging in or creating anything.
- Ask before buying assets or subscriptions, before uploading assets publicly, and before deleting user-supplied files.
- Respect each site's terms and rate limits; no bulk scraping of asset sites. Do not strip authors' credits or watermarks. Not legal advice on licensing.
