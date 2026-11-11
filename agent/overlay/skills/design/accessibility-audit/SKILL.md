---
name: accessibility-audit
description: "Audit a site against WCAG 2.2 AA with axe-core, pa11y and manual keyboard/screen-reader checks, then report or fix. Use before launch or on request."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [design, accessibility, a11y, wcag, axe, pa11y, playwright, audit]
    related_skills: [ui-design-system-tokens, landing-page-design-review, fullstack-webapp, testing]
---

# Accessibility audit (axe + pa11y)

Use when the user wants to know if a site is accessible, needs a WCAG report, got an accessibility complaint, or wants a11y checks in CI. Automated tools find roughly a third of issues; the manual pass is not optional.

## Inputs to ask for
- URL(s) or local project; the key pages and flows (home, signup, checkout, dashboard). Default: up to 10 pages from the sitemap or main nav.
- Target standard: WCAG 2.2 AA unless told otherwise (EN 301 549 / ADA / Section 508 all map onto it).
- Whether pages need login (vault label), and whether you may fix code (repo path) or only report.

## Setup (free tools)
```bash
mkdir -p ~/synus/projects/<slug>/a11y && cd ~/synus/projects/<slug>/a11y
npm init -y >/dev/null
npm i -D @axe-core/cli pa11y-ci @axe-core/playwright playwright
npx playwright install chromium        # if libs are missing, `npx playwright install-deps` needs sudo: ask first
npx browser-driver-manager install chrome   # needed by @axe-core/cli if it cannot find Chrome/ChromeDriver
```
Put the page list in `urls.txt`, one URL per line.

## Procedure
1. Automated scan with axe (per page, WCAG tags only):
   ```bash
   mkdir -p out
   while read -r u; do
     n=$(echo "$u" | sed -E 's#https?://##; s#[^A-Za-z0-9]+#_#g')
     npx axe "$u" --tags wcag2a,wcag2aa,wcag21a,wcag21aa,wcag22aa --save "out/axe-$n.json" --exit || true
   done < urls.txt
   ```
2. Second engine with pa11y-ci (HTML_CodeSniffer + axe), `.pa11yci.json`:
   ```json
   { "defaults": { "standard": "WCAG2AA", "runners": ["axe", "htmlcs"], "timeout": 60000,
                   "chromeLaunchConfig": { "args": ["--no-sandbox"] } },
     "urls": ["https://example.com/", "https://example.com/pricing"] }
   ```
   `npx pa11y-ci --config .pa11yci.json --json > out/pa11y.json || true`
3. Flows and states (dialogs open, menus expanded, form errors shown, logged-in pages) with Playwright + axe, `flows.spec.mjs`:
   ```js
   import { test, expect } from '@playwright/test';
   import AxeBuilder from '@axe-core/playwright';
   test('signup form errors', async ({ page }) => {
     await page.goto(process.env.BASE_URL + '/signup');
     await page.getByRole('button', { name: /sign up/i }).click();   // trigger validation
     const r = await new AxeBuilder({ page }).withTags(['wcag2a','wcag2aa','wcag22aa']).analyze();
     expect(r.violations.map(v => `${v.id}: ${v.nodes.length}`)).toEqual([]);
   });
   ```
   `npm i -D @playwright/test && BASE_URL=https://example.com npx playwright test flows.spec.mjs`
4. Manual checks (do them in headed-equivalent Playwright scripts with screenshots, or reason from DOM/screenshots):
   - Keyboard: Tab through every page; focus always visible, logical order, no traps, skip link works, menus/dialogs operable with Enter/Space/Escape, focus returns after closing a dialog.
   - Screen-reader semantics: one `h1`, no skipped heading levels, landmarks (`header/nav/main/footer`), buttons are `<button>`, links have meaningful names, form inputs have labels, errors announced (`aria-live` or `aria-describedby`). Dump the accessibility tree with `await page.locator('body').ariaSnapshot()` (`page.accessibility.snapshot()` is deprecated).
   - Zoom/reflow: 320 px wide viewport and 200% text without loss of content (screenshot at 320x800).
   - Motion: honors `prefers-reduced-motion`; no autoplay > 5 s without pause.
   - Media: images have useful alt (decorative = `alt=""`), video captions, no info by color alone.
   - Target size: interactive targets >= 24x24 CSS px (WCAG 2.2 2.5.8).
5. Merge and dedupe: group by rule id and selector pattern (the same component failing on 10 pages is one issue). For each issue record: WCAG criterion, severity (critical/serious/moderate/minor from axe impact), pages affected, example selector, who is affected, concrete fix (code snippet).
6. Write `out/REPORT.md`: summary (pages tested, tools and versions, standard, counts by severity), top 5 fixes by user impact, full issue table, manual-check results, and the explicit limits ("automated + manual spot checks; not a certified conformance audit"). Copy to `~/synus/outputs/<slug>/a11y/`.
7. Fixing (if allowed): branch, fix shared components first (biggest reach), re-run steps 1-3, show before/after counts. Fix color contrast in tokens (see `ui-design-system-tokens`) rather than per element. Prefer native HTML over ARIA.
8. Prevent regressions: add the pa11y-ci config or the Playwright axe test to the project CI and document it in NOTES.md.

## Definition of done
- Every listed page scanned by both axe and pa11y; key flows scanned in their interactive states.
- Manual keyboard, semantics, reflow and media checks done and recorded with pass/fail per item.
- Report lists deduplicated issues with WCAG criterion, severity, location and fix; zero critical/serious left if fixes were in scope.
- Tool versions noted (`npx axe --version`, `npx pa11y-ci --version`).

## Pitfalls
- Zero automated violations does not mean accessible. Say so in the report.
- Scanning before the SPA finishes rendering gives false passes; wait for a stable selector (`--load-delay 3000` for axe CLI, `wait` actions in pa11y).
- Color-contrast "incomplete" results (gradients, images behind text) need manual checking, not ignoring.
- Do not add `role`/`aria-*` to silence tools; wrong ARIA is worse than none.
- Overlay widgets ("one-line accessibility") do not fix issues; do not recommend them.

## Safety and legal
Scan only sites the user owns or is authorized to test; keep it to the agreed page list with modest concurrency, and respect robots.txt and rate limits. For logged-in pages, read the vault entry by label inside the script, submit it only to its `site_url`, and keep passwords out of URLs, screenshots, reports and logs. Ask before pushing fixes, changing production, or publishing an accessibility statement. Compliance and legal exposure (ADA, EAA, Section 508) are informational here, not legal advice; recommend an accessibility specialist or lawyer for formal conformance claims.
