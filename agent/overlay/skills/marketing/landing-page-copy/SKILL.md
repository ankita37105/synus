---
name: landing-page-copy
description: "Write conversion-focused landing page copy (hero, benefits, proof, objections, CTA) and optionally build the page as a modern single-file HTML page."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [marketing, copywriting, landing-page, conversion, cta]
    related_skills: [single-file-web-page, competitor-research, fullstack-webapp, on-page-optimization]
---

# Landing page copy

## Inputs to get (infer what you can, ask only the rest)
Offer, audience and their top pain, the one action wanted (the single CTA), price/terms, real proof (numbers, testimonials, logos, guarantees), brand voice, constraints (claims that need legal care). Never invent testimonials, stats, logos or awards; use clearly marked placeholders instead.

## Structure
1. **Hero**: headline = outcome for the reader in plain words (under 12 words); subhead = how/for whom; primary CTA button with a specific verb ("Start free trial", not "Submit"); one supporting visual or demo.
2. **Proof strip**: logos/numbers/rating directly under hero (real only).
3. **Problem -> solution**: 2-3 sentences naming the pain in the reader's language, then the product as the bridge.
4. **Benefits (3-5)**: each = benefit headline + one line of how + concrete detail. Features support benefits, not replace them.
5. **How it works**: 3 steps.
6. **Social proof**: specific testimonials (name, role, result), case study snippet.
7. **Objections / FAQ**: price, risk, setup time, data/security, cancellation. Answer plainly.
8. **Offer + risk reversal**: guarantee, free tier, cancel anytime (only if true).
9. **Final CTA**: repeat the same action; restate the outcome.

## Writing rules
Second person; specific over vague ("cuts invoicing from 2 hours to 10 minutes", only if true); one idea per section; short sentences; cut adjectives like "powerful, seamless, revolutionary"; one CTA goal per page; mobile-first reading.

## Deliver
- `copy.md` with sections labeled, 3 headline variants, 2 CTA variants, meta title/description, and an A/B test suggestion (one variable).
- List every claim that needs the user's verification.

## Build the page (when the user wants the actual page, not just copy)
Write the copy above first, then design and build. Do not jump straight to markup.
- **In cloud chat (no shell, `create_file` available):** `load_skill` `single-file-web-page` and follow it. Read its `template.html` with `read_skill_file` and adapt it: pick a design direction from the subject (type pairing, palette as CSS variables, one standout element), drop your copy into the section order above, replace the template's SVG art with illustrations about THIS product, delete sections you have no real content for (proof, testimonial). Output ONE complete self-contained HTML document with `create_file kind=html` (inline CSS/JS, no Tailwind/Bootstrap/jQuery CDNs, no placeholder image boxes), then tell the user they can preview it in the chat and ask for changes.
- **With a shell / real project:** use the project's stack or the `fullstack-webapp` skill; same design rules.
- Either way: mobile-first and responsive, dark-mode aware, accessible (contrast >= 4.5:1, labels, alt text, visible focus), fast (no heavy libraries), one CTA repeated in hero and final band. Forms need validation and a working submit path (`mailto:` or the user's endpoint); analytics only if asked. If you can take screenshots, check desktop and 375 px; otherwise review the code against the `single-file-web-page` checklist.
