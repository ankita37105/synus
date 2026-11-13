---
name: svg-logo-and-icon-creation
description: "Hand-write clean SVG logos, icons and favicons, optimize, and export PNG/ICO sets. Use when a project needs a mark, icon set or app icon."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [design, svg, logo, logo-design, icon, icon-set, app-icon, favicon, wordmark, brand-mark, branding, vector, svgo]
    related_skills: [ui-design-system-tokens, landing-page-design-review, fullstack-webapp]
---

# SVG logo and icon creation

Use when the user needs a logo, wordmark, favicon, app icon, or a small consistent icon set, and vector output is acceptable. For photo-real or illustrative artwork, say this skill is not the right tool.

## Inputs to ask for
- Name, one-line description of the product, audience, and 3 adjectives for the feel (e.g. calm, technical, friendly).
- Colors (hex) or the project's tokens; any existing logo to refine.
- Required outputs: logo (horizontal + stacked + mark only), favicon, PWA/app icons, social preview, icon list.
- Things to avoid (competitor marks, symbols with unwanted meaning).

## Tools (all free)
```bash
command -v rsvg-convert inkscape magick convert
npm i -g svgo || npm i -D svgo                # optimizer (or use npx svgo)
# PNG export: rsvg-convert (apt: librsvg2-bin) or inkscape; ICO: ImageMagick (apt: imagemagick). apt needs sudo: ask, or fall back to:
uv venv .venv && . .venv/bin/activate && uv pip install cairosvg pillow   # Ubuntu 24.04 blocks system-wide pip (PEP 668); cairosvg needs libcairo2
# validation: xmllint (apt: libxml2-utils)
```

## Procedure
1. Work in `~/synus/projects/<slug>/brand/` with `src/`, `dist/`. `git init` if standalone.
2. Concepts: write 3-4 distinct directions (geometric monogram, abstract symbol, wordmark, mascot-lite) as plain SVG on a 64x64 or 512x512 grid. Rules for every file:
   - `viewBox="0 0 64 64"`, no fixed `width/height` in source, no embedded raster images, no external fonts.
   - Simple geometry: `rect`, `circle`, `path` with integer or .5 coordinates; 2-3 colors max; stroke icons use `stroke-width` 2 on 24 grid, `stroke-linecap="round"`, `fill="none"`.
   - Wordmarks: convert text to paths (`inkscape src/word.svg --export-text-to-path --export-plain-svg --export-filename=dist/word.svg`) or hand-draw letterforms; only use fonts whose license permits logo use (OFL fonts from Google Fonts are fine).
   - Add `<title>` for accessibility; use `currentColor` in UI icons so they inherit text color.
   Example mark:
   ```svg
   <svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img"><title>Acme</title>
     <rect width="64" height="64" rx="14" fill="#4f46e5"/>
     <path d="M18 46 32 16l14 30M23 36h18" fill="none" stroke="#fff" stroke-width="6" stroke-linecap="round" stroke-linejoin="round"/>
   </svg>
   ```
3. Render a contact sheet and look at it (vision): each concept at 16, 32, 64, 256 px, on light and dark backgrounds, plus monochrome.
   ```bash
   for s in 16 32 64 256; do rsvg-convert -w $s -h $s src/mark.svg -o dist/mark-$s.png; done
   # without rsvg: python3 -c "import cairosvg;cairosvg.svg2png(url='src/mark.svg',write_to='dist/mark-256.png',output_width=256,output_height=256)"
   ```
   Reject concepts that blur or lose shape at 16-32 px. Show the user the sheet; let them choose and request tweaks before producing the full set.
4. Optimize: `npx svgo --multipass -f src -o dist` (svgo v4 keeps `viewBox` and `<title>` by default; on v3, `removeTitle` is in the default preset and strips `<title>`, so use `npx svgo@4` or a config that disables it). Verify the optimized file renders identically.
5. Export set to `dist/`:
   ```bash
   for s in 16 32 48 180 192 512; do rsvg-convert -w $s -h $s dist/mark.svg -o dist/icon-$s.png; done
   magick dist/icon-16.png dist/icon-32.png dist/icon-48.png dist/favicon.ico      # 'convert' on ImageMagick 6
   cp dist/mark.svg dist/favicon.svg
   ```
   `apple-touch-icon.png` = 180 px with a solid background (no transparency). Maskable PWA icon: keep the mark inside the central 80% safe zone. Social card 1200x630 PNG if requested.
   HTML snippet for the user:
   ```html
   <link rel="icon" href="/favicon.ico" sizes="any">
   <link rel="icon" href="/favicon.svg" type="image/svg+xml">
   <link rel="apple-touch-icon" href="/apple-touch-icon.png">
   ```
6. Icon sets: draw on one grid (24x24, 2px stroke, 2px padding), consistent corner radius and terminals. Prefer extending a permissive open set (Lucide ISC, Heroicons MIT, Tabler MIT) over drawing from scratch; keep their license file.
7. Write `brand/BRAND.md`: chosen concept, colors (hex), clear space, minimum size, do/don't (no stretching, no recoloring outside palette), file index. Copy `dist/` and `BRAND.md` to `~/synus/outputs/<slug>/brand/` and zip if many files.

## In Synus cloud (no shell)
No rsvg-convert, inkscape, ImageMagick, cairosvg, svgo or xmllint: skip the Tools block and the render/optimize/export commands in steps 3-5. PNG/ICO export is not possible here; say so and deliver SVGs.
1. Hand-write each concept as a complete, already-minimal SVG (rules in step 2): `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img">` + `<title>`, integer coordinates, flat fills, no `<text>` in the final logo (draw letterforms as paths), no comments or editor metadata.
2. Contact sheet instead of PNG renders: `create_file kind=html`, one complete HTML document showing every concept as inline SVG at 16, 32, 64 and 256 px (`width`/`height` attributes) on a light tile, a dark tile and in monochrome (`fill="currentColor"`), labelled. The user previews it in chat and picks one.
3. Final files: one `create_file kind=svg` per asset (`mark.svg`, `logo-horizontal.svg`, `logo-stacked.svg`, `favicon.svg` with a solid rounded-square background so it reads at 16 px; UI icons on a 24 grid with `stroke="currentColor"`).
4. `BRAND.md` via `create_file kind=md` (colors, clear space, min size, do/don't, file list, the `<link rel="icon">` snippet). Tell the user PNG/ICO sizes can be exported on a server run or with any SVG-to-PNG tool.
Self-check before each call: `viewBox` present, tags balanced, no external refs, no strokes thinner than ~1/16 of the box.

## Definition of done
- Valid SVGs (`xmllint --noout dist/*.svg` or open in the browser), `viewBox` present, no raster or external refs, optimized.
- Mark legible at 16 px and in single-color; works on light and dark.
- Requested PNG/ICO sizes exported with correct pixel dimensions (`file dist/*.png` or `identify`).
- BRAND.md and the contact sheet delivered; the user approved the concept.

## Pitfalls
- Overly detailed marks: thin lines and small gaps vanish at favicon size. Design at small size first.
- Live `<text>` in logos renders with whatever font the viewer has. Always outline text.
- Gradients, filters and masks bloat files and fail in some renderers; use flat color unless asked.
- svgo can merge paths or drop IDs used by CSS/JS animations; disable `cleanupIds` for animated icons.

## Safety and legal
Do not copy or closely imitate existing trademarks, logos or mascots, even if the user asks; offer an original direction. Do not claim a design is trademark-cleared: suggest the user run a trademark search (e.g. their national registry, WIPO Global Brand Database) and ask a lawyer before filing; this is not legal advice. Only use assets and fonts whose licenses allow it and record them in BRAND.md. Ask before replacing an existing logo in a live site or publishing brand files.
