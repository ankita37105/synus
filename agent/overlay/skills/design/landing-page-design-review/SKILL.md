---
name: landing-page-design-review
description: "Review a landing page's design, copy and conversion flow with screenshots and a prioritized fix list. Use before launch or when a page underperforms."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [design, landing-page, ux, conversion, copywriting, playwright, lighthouse, review]
    related_skills: [ui-design-system-tokens, accessibility-audit, fullstack-webapp]
---

# Landing page design review

Use when the user asks "review my landing page", "why is nobody signing up", or wants a pre-launch design check. Output is a written review with annotated screenshots and a ranked fix list; implement fixes only if asked.

## Inputs to ask for
- URL (or local project path) and the one primary action the page should drive (signup, buy, book a call, download).
- Target audience and what they are comparing against (1-3 competitor URLs, optional).
- Any data: current conversion rate, traffic source, heatmaps. Not required.
- Whether you may change the code afterwards, and in which repo.

## Procedure
1. Set up: `mkdir -p ~/synus/projects/<slug>/review ~/synus/outputs/<slug>` and work in `review/`.
2. Capture what visitors see (Playwright, free):
   ```bash
   npm init -y >/dev/null && npm i -D playwright && npx playwright install chromium
   npx playwright screenshot --full-page --viewport-size=1440,900 "$URL" desktop.png
   npx playwright screenshot --full-page --viewport-size=375,812  "$URL" mobile.png
   npx playwright screenshot --viewport-size=1440,900 "$URL" desktop-fold.png   # above the fold only
   npx playwright screenshot --viewport-size=375,812  "$URL" mobile-fold.png
   ```
   If `npx playwright install chromium` needs system libraries, `npx playwright install-deps` requires sudo: ask, or use an existing system Chromium.
3. Performance and basics (Lighthouse, free):
   ```bash
   npx -y lighthouse "$URL" --quiet --chrome-flags="--headless=new --no-sandbox" \
     --only-categories=performance,accessibility,best-practices,seo \
     --output=json --output=html --output-path=./lh
   python3 -c "import json;d=json.load(open('lh.report.json'));print({k:round(v['score']*100) for k,v in d['categories'].items()});a=d['audits'];print('LCP',a['largest-contentful-paint']['displayValue'],'CLS',a['cumulative-layout-shift']['displayValue'],'TBT',a['total-blocking-time']['displayValue'])"
   ```
4. Look at the screenshots yourself (vision) and score each area 1-5 with evidence:
   - 5-second test: from `desktop-fold.png` alone, can you say what it is, who it is for, and what to do next?
   - Headline: specific outcome, not a slogan. Subhead explains how. One primary CTA, visible above the fold on mobile, with a verb ("Start free trial").
   - Visual hierarchy: one focal point per section, clear type scale, enough whitespace, consistent spacing and colors (inconsistency suggests running `ui-design-system-tokens`).
   - Trust: real testimonials with names, logos used with permission, pricing clarity, guarantees, contact info, privacy link.
   - Friction: form fields count, surprise signup walls, popups on load, cookie banner covering the CTA.
   - Mobile: tap targets >= 44px, no horizontal scroll, readable 16px body text, sticky elements not hiding content.
   - Speed: LCP < 2.5 s, CLS < 0.1, images in modern formats and sized.
   - Accessibility quick pass: contrast, alt text, heading order (full audit: `accessibility-audit`).
5. Competitors (optional): capture the fold of each with the same commands and compare positioning and offer, not pixel styling. Respect robots.txt and ToS; screenshots for internal review only.
6. Write `review.md`:
   - Summary: 3 sentences, overall verdict, the single biggest problem.
   - Scorecard table (area, score, evidence).
   - Prioritized fixes: impact (high/med/low) x effort (S/M/L), each with the concrete change ("Replace headline 'Reimagine work' with 'Ship client reports in 5 minutes'"), and where in the code if you have the repo.
   - 2-3 A/B test ideas with a measurable hypothesis.
   Copy `review.md`, screenshots and `lh.report.html` to `~/synus/outputs/<slug>/`.
7. If asked to implement: branch, apply high-impact/low-effort fixes first, re-run steps 2-3, and include before/after screenshots and scores.

## Definition of done
- Desktop and mobile full-page plus above-the-fold screenshots captured.
- Lighthouse scores and Core Web Vitals recorded.
- Every finding cites evidence (screenshot area, metric, or copy quote) and a concrete fix; at most ~10 fixes, ranked.
- Deliverables in `~/synus/outputs/<slug>/`, summarized with paths.

## Pitfalls
- Reviewing only desktop: most landing traffic is mobile. Start with `mobile-fold.png`.
- Taste-only feedback ("make it pop") is useless; tie each point to clarity, trust, friction or speed.
- Lighthouse from a VPS differs from real users; label it lab data. Run twice and take the median if scores look noisy.
- Pages behind login or geo/consent walls: screenshots may show the banner, not the page. Note it; dismiss consent banners with the least-permissive option in a Playwright script if needed.
- Do not promise conversion lifts; frame them as hypotheses to test.

## Safety
Review only pages the user owns or public pages; no load testing or aggressive crawling. If the page is behind a login, use the vault entry by label, read the password only inside the Playwright script, submit it only to that entry's `site_url`, and never put it in screenshots, logs or the report. Ask before editing production code, deploying changes, or publishing the review anywhere. Do not fabricate testimonials, reviews, user counts or claims in suggested copy.
