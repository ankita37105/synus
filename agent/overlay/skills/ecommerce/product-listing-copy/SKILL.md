---
name: product-listing-copy
description: "Write product titles, descriptions, bullets and SEO metadata from specs. Use when the user needs store or marketplace listings written or improved."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [ecommerce, copywriting, product-description, seo, marketplace, csv, shopify, woocommerce]
    related_skills: [landing-page-copy, on-page-optimization, keyword-research, store-setup-woocommerce-or-medusa]
---

# Product listing copy

Use when the user wants product pages, marketplace listings (Amazon, Etsy, eBay) or a catalog CSV written or rewritten. Output is copy files the user (or a store import) can use; publishing is a separate, approved step.

## 1. Inputs to ask for
- Product facts: name, materials, dimensions, weight, variants (size/color), what is in the box, care, warranty, origin. A spec sheet, supplier page or existing CSV is ideal.
- Target buyer and the 1-3 problems the product solves; brand voice (one example sentence they like).
- Channel(s) and their limits (see table). Language/locale and units (metric/imperial).
- Primary keyword per product (or permission to pick from search intent), plus words to avoid.
- Claims the user can back up (certifications, test results). Never invent these.

## 2. Channel limits (check the current rules; they change)
| Channel | Title | Other |
|---|---|---|
| Own store (WooCommerce/Medusa/Shopify) | ~60 chars for SEO title | meta description 140-160 chars |
| Amazon | usually <= 200 chars, often 75-80 enforced by category | 5 bullets, ~250 chars each, no promo words |
| Etsy | <= 140 chars | 13 tags, each <= 20 chars |
| eBay | <= 80 chars | item specifics matter more than prose |

## 3. Procedure
1. Create `~/synus/projects/<slug>/listings/` and put source facts in `facts.csv` (one row per SKU). Never write copy without a facts row.
2. For each SKU produce: title, 3-5 benefit-led bullets (benefit first, then the fact that proves it), a 80-200 word description (hook, use cases, specs, care/warranty), SEO title, meta description, URL handle, image alt texts, and tags.
3. Structure: lead with who it is for and the outcome; put hard specs in a scannable list; end with a reassurance line (shipping/returns as the user actually offers them).
4. Write to `listings/out.csv` with columns matching the import target (e.g. WooCommerce: `SKU,Name,Short description,Description,Tags`). For HTML descriptions use only `<p><ul><li><strong>`.
5. Check lengths and banned words automatically:
   ```bash
   python3 - <<'PY'
   import csv
   LIM={"Name":140,"SEO title":60,"Meta description":160}
   BAN=["best","#1","guaranteed","cure","free shipping"]  # adjust per channel/user
   for r in csv.DictReader(open("listings/out.csv")):
       for k,n in LIM.items():
           if k in r and len(r[k])>n: print(r.get("SKU"),k,"too long",len(r[k]))
       for w in BAN:
           if w.lower() in " ".join(r.values()).lower(): print(r.get("SKU"),"check word:",w)
   PY
   ```
6. Show 2-3 samples to the user for voice approval before generating the full catalog.
7. Optional: add Product JSON-LD (name, sku, brand, offers, price, availability) for own-store pages.

## 4. Quality bar
- Every claim traces to `facts.csv` or user input; numbers and units identical to the source.
- No duplicate descriptions across variants (vary the opening and use cases); no keyword stuffing (primary keyword in title, first sentence, once more at most).
- All limits pass the check script; spelling checked (`aspell` or `codespell` if installed).
- Readable at a glance: bullets <= 2 lines, grade 8 reading level or simpler.

## 5. Pitfalls
- Copying competitor or manufacturer text verbatim (duplicate content, copyright). Rewrite from facts.
- Health, safety, eco or "made in" claims without proof are legal risks (FTC/ASA/consumer law). Flag them for the user.
- Marketplace rules forbid prices, promos, contact info or HTML in some fields.
- Wrong variant facts copied across SKUs. Generate per row, not by search-and-replace.

## 6. Safety
- Do not upload or publish listings to a live store or marketplace without the user's explicit approval; use the store's draft status where possible.
- Store/marketplace logins come from the Env vault by label only; never print them.
- No fake reviews, fake scarcity ("only 2 left" when untrue) or fake discounts. Regulated products (supplements, cosmetics, medical devices, children's items) need the user to confirm compliant wording; this is not legal advice.
