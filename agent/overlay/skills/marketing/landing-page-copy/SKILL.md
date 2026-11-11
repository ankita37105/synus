---
name: landing-page-copy
description: "Write conversion-focused landing page copy (hero, benefits, proof, objections, CTA) and optionally build the page."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [marketing, copywriting, landing-page, conversion, cta]
    related_skills: [competitor-research, fullstack-webapp, on-page-optimization]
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
- If building the page: static HTML + Tailwind or the `fullstack-webapp` skill; fast, accessible (contrast, alt text, labels), form with validation and a working submit path, analytics only if the user asked. Screenshot at desktop and 375 px to verify.
- List every claim that needs the user's verification.
