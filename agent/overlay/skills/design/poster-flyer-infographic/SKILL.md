---
name: poster-flyer-infographic
description: "Design a print-ready poster, flyer, infographic or banner as one self-contained file: SVG with a viewBox at the print aspect ratio, or single-page HTML with @page print CSS (A4, A3, Letter, Tabloid). Strong hierarchy, grid, palette, inline SVG illustration, no empty placeholder boxes; delivered via create_file kind=svg or kind=html."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [poster, flyer, infographic, banner, print, event-poster, leaflet, one-pager, svg, graphic-design]
    related_skills: [single-file-web-page, svg-logo-and-icon-creation, charts-and-visualization, ui-design-system-tokens, accessibility-audit]
---

# Poster, flyer and infographic

Use when the user wants an event poster, flyer, leaflet, one-page infographic, banner, sign, menu board or "something to print/post". The deliverable is ONE self-contained file: an SVG (best for posters, banners, social images) or a single-page HTML (best for text-heavy flyers and infographics that will be printed from a browser). No image files, no external assets except an optional Google Fonts link.

The bar: it reads from across a room in 3 seconds (what, when, where). Avoid: everything centered at one size, five fonts, clip-art, rainbow palettes, text over busy art, grey "image here" boxes, Lorem ipsum.

## In Synus cloud (no shell)
- Do NOT run Inkscape, rsvg-convert, Chrome headless, ImageMagick, pip or any shell step. You cannot screenshot or export PNG/PDF yourself.
- Poster / banner / social graphic: call `create_file` with `kind: "svg"`, `filename: "<event>-poster.svg"`, and `content:` one complete `<svg xmlns="http://www.w3.org/2000/svg" viewBox="...">...</svg>` document (no fragment, no markdown fences).
- Text-heavy flyer, menu, infographic with many sections: `create_file` with `kind: "html"`, one complete document from `<!doctype html>` to `</html>`, inline `<style>` with the `@page` rules below, illustrations as inline SVG.
- Inputs: `read_file` for uploaded briefs/data (csv/xlsx numbers for an infographic), `view_image` to look at an uploaded logo or reference poster (you cannot embed the uploaded image; redraw a simple logo as SVG or leave a clearly labeled logo area the user fills), `web_search`/`fetch_url` only for facts the user asked you to look up.
- Do not use `kind: "pdf"` for a designed poster: the pdf renderer takes Markdown and loses layout. Tell the user to open the html/svg and Print > Save as PDF (paper size set, margins "None", "Background graphics" on).
- For edits, regenerate the whole file with `create_file` again.

On server (VPS) runs with a shell you may additionally export: `rsvg-convert -d 300 -p 300 -f pdf` or Chrome headless `--print-to-pdf` for the HTML, and `rsvg-convert -w 3508` for a 300 dpi A4 PNG. The SVG/HTML source stays the master.

## Step 1. Brief (infer, ask only if blocking)
- Purpose and the ONE action (attend, scan QR, call, visit, buy). Audience and where it hangs (corridor, cafe window, Instagram, conference board).
- Hard facts: title, date + weekday + time, venue/address, price, contact/URL, organizer. Never invent dates, prices, speakers or sponsors; use bracketed placeholders like `[Venue address]` and list them for the user.
- Format: default A4 portrait if unstated; US users default to Letter. Social: 1080x1350 (portrait post) or 1080x1080.

## Step 2. Size, aspect ratio, resolution
| Format | Size | SVG viewBox (mm units) | 300 dpi pixels |
|---|---|---|---|
| A4 | 210 x 297 mm | `0 0 210 297` | 2480 x 3508 |
| A3 | 297 x 420 mm | `0 0 297 420` | 3508 x 4961 |
| A5 flyer | 148 x 210 mm | `0 0 148 210` | 1748 x 2480 |
| US Letter | 8.5 x 11 in | `0 0 216 279` | 2550 x 3300 |
| Tabloid | 11 x 17 in | `0 0 279 432` | 3300 x 5100 |
| Banner 3:1 | e.g. 1800 x 600 mm | `0 0 1800 600` | (large format: 100-150 dpi is fine) |

- SVG: set `width="210mm" height="297mm"` plus the matching viewBox so 1 user unit = 1 mm and it prints at true size. Vector art is resolution-independent; "300 dpi" matters only for raster exports and for any embedded photo (needs width_px >= width_in x 300).
- Safe area: keep all text >= 8 mm from the trim edge (A4/Letter), 12 mm on A3+. For professional printing add 3 mm bleed: extend background shapes to `-3` .. `213`, keep text inside the safe area, and mention bleed to the user.
- Type sizes at A4 (scale x1.4 for A3): headline 28-60 mm cap-to-cap feel (font-size 18-30 in mm units), subhead 8-11, body >= 4 (about 11-12 pt), fine print >= 3. Nothing smaller than 7 pt on print.

## Step 3. Hierarchy (decide before drawing)
Rank content into exactly three levels and size them with big jumps (about 1 : 2.5 : 6):
1. **Hook**: event name or the single big claim/number. Biggest, boldest, one or two lines.
2. **Key facts**: date/time, place, price/CTA. Grouped in one block, scannable, each on its own line, with a small icon each.
3. **Detail**: description (max 40 words on a poster), lineup/agenda, sponsors, fine print, URL/QR area.
Cut anything that is not in these three. If the user gave a wall of text, summarize it and offer the full text as a separate doc.

## Step 4. Grid and composition
- Use a 12-column (portrait) or 6x8 modular grid with margins = safe area and gutters ~4-5 mm. Align every block to it; consistent left edges beat centered stacks.
- Pick one composition: (a) big illustration top 55-60% + text band below; (b) oversized type as the image, filling the width; (c) split: color field left with headline, facts right; (d) infographic: title band, 3-6 modules in a grid, source line at the bottom.
- One focal point. Leave 25-35% breathing room. Read path: hook -> visual -> facts -> CTA (Z or F pattern).

## Step 5. Palette and type
- Palette as named roles: background, ink (text), primary, accent, one tint. Max 3 hues plus neutrals. Tie it to the subject (jazz night: deep navy + brass; farmers market: leaf green + tomato + cream; tech meetup: ink black + electric lime). Avoid pure #000 on #fff for large fields; use off-black/off-white.
- Contrast: text vs its background >= 4.5:1 (body) and >= 3:1 (headline). Never put text directly over a detailed illustration; use a solid band or a scrim.
- Type: max 2 families (display + text), e.g. "Bricolage Grotesque"/"Inter", "Fraunces"/"Work Sans", "Archivo Black"/"Archivo", with robust fallbacks (`system-ui, sans-serif`). Headline tight tracking and line-height 0.95-1.05; all-caps only for short labels with +5-10% letter-spacing.
- In SVG, set fonts once in `<style>` inside `<defs>` with classes (`.h1 {font: 800 24px 'Archivo Black', system-ui, sans-serif}`) instead of repeating attributes. SVG text does not wrap: break lines yourself with `<tspan x=".." dy="1.1em">`, keep each line short, and estimate width (average glyph ~0.55 x font-size) so nothing overflows the safe area.

## Step 6. Illustration (inline SVG, never empty boxes)
- Draw a real subject illustration from simple shapes in palette colors: concert -> stylized guitar/sound waves/stage lights; bake sale -> cupcakes; run/charity -> route line + sneakers; workshop -> laptop + spark; science fair -> flask + molecules. Big, confident shapes, 3-4 colors, one detail layer. Geometric/abstract compositions (circles, arcs, halftone dot patterns via `<pattern>`) are a good fallback.
- No grey rectangles, no "Image goes here", no `<image href>` to stock photos or hotlinks. If the user needs their photo or logo, draw a tasteful labeled frame (`[Your logo]`) only when they confirm they will add it, and say so.
- QR code: you cannot generate a real scannable QR. Leave a 25-30 mm square labeled "QR: [URL]" with the URL printed under it, and tell the user to paste a real QR there; always print the URL as text too.
- Icons for facts: consistent 24x24 stroke icons (calendar, pin, clock, ticket) scaled down, `fill="none" stroke="currentColor"`.

## Step 7. Infographic specifics
- One question in the title ("Where our 2025 budget went"), a one-line takeaway under it.
- 3-6 modules, each = big number or small chart + 1-line label. Draw charts directly in SVG: bars as `<rect>` with heights computed from the data (show your scale: max value -> max height), donuts with `stroke-dasharray` on a circle (circumference = 2 x pi x r), icons arrays for counts.
- Label values directly on marks; no legends if avoidable; one highlight color for the key fact, neutral for the rest. Units always. Add a "Source: ..." line. Double-check every number against the input data.

## Step 8. HTML print template essentials
```html
<style>
@page { size: A4 portrait; margin: 0; }      /* A3 | letter | 11in 17in */
html, body { margin: 0; }
.sheet { width: 210mm; height: 297mm; padding: 10mm; box-sizing: border-box;
  display: grid; grid-template-columns: repeat(12, 1fr); gap: 5mm; overflow: hidden;
  -webkit-print-color-adjust: exact; print-color-adjust: exact; }
@media screen { body { background: #ddd; } .sheet { margin: 10mm auto; box-shadow: 0 2mm 8mm #0003; } }
@media print { .sheet { break-after: page; } }
</style>
```
Use mm/pt units inside `.sheet`, `:root` CSS variables for the palette, one `.sheet` per page (a flyer is one sheet; a two-sided flyer is two). No scrolling layouts, no animations, no JS needed.

## Step 9. Self-review (you cannot see it, so check the code)
- [ ] 3-second test: hook, date/time, place, CTA are the four most prominent things.
- [ ] viewBox / `@page` size matches the chosen format; text inside the safe area; SVG line widths estimated so no line overflows.
- [ ] Max 2 fonts, max 3 hues; contrast okay for every text-on-color pair.
- [ ] A real illustration or chart is present; no placeholder boxes, no Lorem ipsum; all facts either from the user or bracketed.
- [ ] Every chart value matches the data; units and source shown.
- [ ] Well-formed XML for SVG (escape `&` as `&amp;`, close every tag, `xmlns` set); HTML braces balanced.

## Step 10. Deliver
Call `create_file` once with the complete file. Then tell the user briefly: format and size, design direction (fonts, palette, focal visual), bracketed placeholders to replace, and how to print (Print, paper = the format, margins None, background graphics on; print shops want PDF with 3 mm bleed). Offer variants: another palette, a social-size version, or a black-and-white photocopy version.
