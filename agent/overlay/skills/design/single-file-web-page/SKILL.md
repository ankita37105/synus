---
name: single-file-web-page
description: "Build a modern, polished website or single-file HTML web page (small-business website, landing page, homepage, portfolio, product or event page) with no build tools: design direction, CSS tokens, responsive layout, inline SVG art, dark mode, accessible, delivered via create_file kind=html."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [website, website-builder, business-website, small-business-website, personal-website, landing page, landing-page, landing-page-builder, web page, html, homepage, portfolio, ui, css, design, single-file]
    related_skills: [landing-page-copy, ui-design-system-tokens, svg-logo-and-icon-creation, accessibility-audit]
---

# Single-file web page

Use when the user wants a website, landing page, homepage, portfolio, product/event page or any "make me a page". You have no shell, no npm, no build step and cannot take screenshots. The deliverable is ONE self-contained HTML document (inline `<style>` and `<script>`, inline SVG), passed to `create_file` with `kind=html`. The reference skeleton is `template.html` in this skill: read it with `read_skill_file` and adapt it; do not paste it unchanged.

The bar: it should look like a 2025+ product site made by a designer, not a 2012 Bootstrap template. Dated tells to avoid: centered everything, grey placeholder boxes, stock "Lorem ipsum", Arial on white, blue underlined default links, hard drop shadows, a row of three identical cards and nothing else, tiny body text, jQuery/Bootstrap CDNs.

## Step 1. Brief (infer, ask only if truly blocking)
Subject and audience, the ONE action the page drives, real facts you have (name, offer, price, proof). If the user gave little, make sensible choices and say what you assumed. Write the copy first (use the `landing-page-copy` skill for marketing pages): outcome headline under 12 words, specific CTA verb, benefits not features. Never invent testimonials, stats, logos or awards; use clearly bracketed placeholders like `[4.8/5]`.

## Step 2. Design direction (decide before writing code)
Write a 4-line plan for yourself, derived from the subject (a bakery, a dev tool and a law firm must look different):
- **Mood**: 2-3 adjectives (e.g. calm, precise, warm).
- **Type pairing**: one display + one body face, or one family in two weights. Either system stacks only, or one Google Fonts `<link>` with `display=swap` (max 2 families, 2-3 weights each). Good pairings: Fraunces + Inter (editorial warm), Space Grotesk + Inter (technical), Instrument Serif + Geist/Inter (refined), DM Serif Display + DM Sans (classic), Bricolage Grotesque + Figtree (playful), Manrope alone (clean SaaS). Always end the stack with system fallbacks: `ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif` or `ui-serif, Georgia, serif`.
- **Palette**: 5-7 CSS variables: `--bg --surface --text --muted --line --brand --brand-ink --accent`. One brand hue, one accent used sparingly, tinted neutrals (not pure #000/#fff greys). Avoid default clichés unless the brief asks: cream + terracotta serif, black + acid green, purple-blue gradient everything.
- **Layout idea**: one sentence on what makes it memorable (an oversized headline, an illustrated hero, an asymmetric split, a bold color band). Spend boldness in ONE place; keep the rest quiet.

## Step 3. Tokens (top of `<style>`)
- Fluid type with `clamp()`: body ~1rem-1.13rem, h1 ~2.6rem-4.8rem, steps between at ~1.25 ratio. Line-height 1.5-1.7 body, 1.05-1.2 headings. `text-wrap: balance` on headings, `max-width: 65ch` on paragraphs.
- Spacing scale (`--s-1`...`--s-8`), section padding `clamp(4rem, 3rem + 5vw, 8rem)`. Generous whitespace is the single biggest "modern" signal.
- Radii: 2-3 sizes with hierarchy (buttons pill or 10px, cards 16px, big panels 28px), not one radius on everything.
- Shadow: one soft layered shadow token, used on buttons/raised elements only.
- Dark mode: redefine the same variables in `@media (prefers-color-scheme: dark)`; brighten `--brand`, flip `--brand-ink`. Everything else must use variables so it just works.

## Step 4. Section structure (pick what fits; landing-page default)
1. Sticky header: logo (inline SVG mark + name), 3-4 anchor links (hidden on mobile), one CTA button.
2. Hero: h1 outcome, 1-2 sentence lede, primary + secondary button, and a real visual on the side (inline SVG illustration of the product or subject). Two columns at >=56rem, stacked below.
3. Proof strip (real numbers/logos only, else omit).
4. Benefits: 3-5 items in an `auto-fit` grid; make one item different (wide card with its own illustration, or a split image/text row) so it is not a monotone card grid.
5. How it works: 3 numbered steps (numbers only because it is a sequence).
6. Testimonial / case study (real or bracketed placeholder).
7. Pricing or FAQ (`<details>/<summary>`, no JS).
8. Final CTA band repeating the hero action; footer.
Portfolio: hero with name + role + one-line value, selected work grid (each with an SVG/gradient thumbnail, title, 1-line result), about, contact. Event: date/place up top, agenda, speakers, register CTA.

## Step 5. Modern CSS techniques (use these, no frameworks)
- Layout with CSS grid and flex; `grid-template-columns: repeat(auto-fit, minmax(min(100%, 16rem), 1fr))`; container `width: min(100% - 2.5rem, 72rem); margin-inline: auto`.
- Mobile-first: base styles for ~375px, enhance with `@media (min-width: 48rem)` / `56rem`. No horizontal scroll at 320px; tap targets >= 44px.
- Depth, sparingly: one radial-gradient glow behind the hero art, a gradient CTA band, `backdrop-filter` blur only on the sticky header. `color-mix(in oklab, ...)` for tints.
- Micro-interactions: hover lift (`translateY(-1px)`) and color shift on buttons, 150-200ms; `:focus-visible` outline in the accent color.
- Scroll reveal: elements with class `reveal` fade/slide 16px via IntersectionObserver, ONE subtle effect, applied to sections not every word. It must be progressive: content visible without JS; set the `js` class in `<head>` only if IntersectionObserver exists and the user does not prefer reduced motion.
- `@media (prefers-reduced-motion: reduce)` disables transitions, animations and smooth scroll.

## Step 6. Visuals without image files
No empty grey boxes, no broken `<img src="placeholder.jpg">`, no hotlinked stock photos unless the user supplied URLs. Instead:
- Inline SVG illustrations built from simple shapes in palette variables (`fill="var(--brand)"`): a product UI sketch (window, chart line, cards), an abstract scene tied to the subject (cup + steam for a cafe, a route line for travel, stacked blocks for infra), or geometric compositions. Add `role="img"` + `aria-label` for meaningful art, `aria-hidden="true"` for decoration.
- Icons: inline 24x24 stroke SVGs (`fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"`), consistent set, inside a tinted rounded tile.
- Favicon as a data-URI SVG in `<link rel="icon">`.
- Backgrounds: subtle radial gradients or an SVG pattern; never busy textures behind text.

## Step 7. Semantics, accessibility, SEO
- `<!doctype html>`, `<html lang>`, `<meta charset>`, `<meta name="viewport" content="width=device-width, initial-scale=1">`, `<title>` (<60 chars), `<meta name="description">` (<155), `og:title`, `og:description`, `og:type`, `twitter:card`, `theme-color`.
- Landmarks: `header`, `nav aria-label`, `main id="main"`, `section` with headings, `footer`; a skip link. One `h1`, headings in order.
- Contrast: body text >= 4.5:1, large text >= 3:1, in BOTH light and dark palettes. `--muted` is where this usually fails; check it.
- Links/buttons have descriptive text; forms (if any) have `<label>`s, `type`/`autocomplete`, `required`, and a real action (`mailto:` or the user's endpoint), never a dead submit.

## Step 8. Constraints for the single file
- No external JS libraries (no jQuery, Tailwind CDN, Bootstrap, GSAP, Alpine). Vanilla JS under ~40 lines, wrapped in an IIFE.
- Only allowed external resource: one Google Fonts stylesheet (optional). The page must still look right if it fails (good fallbacks).
- Keep total size reasonable (aim < 60 KB). Escape `&`, `<` in text. Use real `href="#id"` anchors for in-page nav.

## Step 9. Self-review before output (you cannot screenshot, so check the code)
- [ ] Every color comes from a variable; dark mode block present and complete.
- [ ] Hero has a real visual, not a placeholder; no Lorem ipsum anywhere.
- [ ] Looks intentional at 375px (stacked, readable, nav collapses) and at 1440px (content max-width, not stretched).
- [ ] Contrast checked for `--muted` and button text in both themes.
- [ ] Reveal is progressive and disabled for reduced motion.
- [ ] All tags closed; CSS braces balanced; no stray template markers.
- [ ] Remove one decorative thing that does not serve the brief.

## Step 10. Deliver
Call `create_file` with `kind=html` and the COMPLETE document from `<!doctype html>` to `</html>` in one call (never a fragment, never "rest unchanged"). Then tell the user, briefly: the design direction you chose (fonts, palette, the standout element), any assumptions and bracketed placeholders they should replace, and that they can preview the page right here in the chat and ask for changes (colors, copy, sections). For edits, regenerate the full file with `create_file` again.
