---
name: ui-design-system-tokens
description: "Build a UI design system as tokens (color, type, spacing, radius) output to CSS vars and Tailwind. Use for new brands or inconsistent UIs."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [design, design-system, tokens, css, tailwind, style-dictionary, color, typography]
    related_skills: [fullstack-webapp, accessibility-audit, landing-page-design-review, svg-logo-and-icon-creation]
---

# UI design system tokens

Use when the user wants a consistent look for an app or site, a brand turned into code, light/dark themes, or when an existing UI has hardcoded colors and spacing everywhere.

## Inputs to ask for (only what you cannot infer)
- Brand: primary color(s) as hex, logo, fonts they own or like. If none, propose 2-3 directions and let them pick.
- Target stack: plain CSS, Tailwind, React Native, or several.
- Themes: light only, light + dark, high-contrast.
- Existing codebase path, if extending rather than starting fresh.

## Procedure
1. Work in `~/synus/projects/<slug>/design-tokens/` (or `tokens/` inside the app repo). `git init` if standalone.
2. Audit first when a codebase exists, so tokens replace real values:
   ```bash
   cd ~/synus/projects/<slug>
   grep -rhoE '#[0-9a-fA-F]{3,8}\b' --include='*.css' --include='*.scss' --include='*.tsx' --include='*.jsx' --include='*.vue' --include='*.html' . | sort | uniq -c | sort -rn | head -40
   grep -rhoE '\b[0-9]+px\b' --include='*.css' --include='*.scss' . | sort | uniq -c | sort -rn | head -30
   ```
   Cluster near-duplicates (for example `#1f2937` vs `#1e2936`) into one token.
3. Define tokens in three tiers in `tokens.json` (W3C Design Tokens format, `$value` / `$type`):
   - Primitives: `color.blue.50..950`, `space.0..16` (4px base: 0,4,8,12,16,24,32,48,64), `radius.sm/md/lg/full`, `font.size.xs..4xl` (modular scale ~1.25), `font.weight`, `line-height`, `shadow.sm/md/lg`, `duration`, `z`.
   - Semantic: `color.bg`, `color.surface`, `color.text`, `color.text-muted`, `color.border`, `color.primary`, `color.primary-fg`, `color.danger`, `color.success`, `color.warning`, `color.focus-ring`. These reference primitives (`{color.blue.600}`).
   - Component (few, optional): `button.radius`, `input.border`, only where a component diverges.
   Build color ramps in OKLCH so steps are perceptually even (keep hue, step lightness ~0.97 down to ~0.25). The `culori` npm package converts and interpolates; or pick by hand and check contrast.
4. Build outputs with Style Dictionary (free, npm):
   ```bash
   npm init -y && npm i -D style-dictionary
   ```
   `sd.config.mjs`:
   ```js
   export default {
     source: ['tokens.json'],
     platforms: {
       css: { transformGroup: 'css', buildPath: 'dist/',
              files: [{ destination: 'tokens.css', format: 'css/variables', options: { outputReferences: true } }] },
       js:  { transformGroup: 'js', buildPath: 'dist/',
              files: [{ destination: 'tokens.mjs', format: 'javascript/es6' }] },
     },
   };
   ```
   Run `npx style-dictionary build --config sd.config.mjs`. Dark theme: a second source `tokens.dark.json` overriding only semantic tokens, emitted under `[data-theme="dark"]` (file `options.selector`).
5. Tailwind: map semantic vars, not primitives. v3: `theme.extend.colors = { bg: 'var(--color-bg)', primary: 'var(--color-primary)' }`. v4: use distinct names, because `--color-primary: var(--color-primary)` is a circular reference: add `prefix: 'ds'` to the Style Dictionary `css` platform (vars become `--ds-color-primary`), then in the main CSS `@theme inline { --color-bg: var(--ds-color-bg); --color-primary: var(--ds-color-primary); }`.
6. Check contrast of every text/background pair with the helper (stdlib Python). Fix failing tokens, not individual components. Exit 1 = some pair below 4.5:1 (pairs marked LARGE/UI-ONLY are acceptable only for large text, borders and icons); exit 2 = nothing matched, so check the var names:
   ```bash
   python3 <skill_dir>/scripts/contrast_check.py dist/tokens.css     # resolves var() refs; checks each theme block
   python3 <skill_dir>/scripts/contrast_check.py '#6b7280' '#ffffff' # one pair
   ```
7. Write `TOKENS.md`: token table, usage rules ("text-muted only for secondary text >= 14px"), do/don't, how to add a token. Render a swatch page `dist/preview.html` (plain HTML using the vars) and screenshot it: `npx playwright install chromium && npx playwright screenshot --full-page dist/preview.html preview.png`.
8. Migrating a codebase: replace hardcoded values in small commits per area; run the app build and spot-check key pages after each.

## Definition of done
- One source of truth (`tokens.json`); CSS/JS outputs regenerate with one documented command.
- All semantic text/bg pairs pass WCAG AA (4.5:1 body text; 3:1 large text, UI borders, focus rings) in every theme.
- Migrated components contain no raw hex/px (the step-2 grep only hits token files).
- `TOKENS.md`, `preview.html` and `preview.png` copied to `~/synus/outputs/<slug>/`.

## Pitfalls
- Too many tokens: 10-14 semantic colors cover most apps. Name by role (`danger`), not by hue (`red`).
- Dark mode is not inverted light mode: lower saturation, lift surfaces with lighter greys rather than shadows, re-check contrast.
- Fonts: only free or licensed fonts (Google Fonts, Fontsource e.g. `npm i @fontsource-variable/inter`). Self-host them. Never copy paid font files.
- Inspiration from public design systems is fine; copying another company's brand or trade dress is not.
- `outputReferences` breaks if a token references a filtered-out token; keep references inside the same build.

## Safety
Edits stay inside the project directory; commit before mass replacements. Ask before pushing to a shared repo or overwriting an existing design system. If a Figma API token or private font CDN login is needed, use its vault label only and never print the value.
