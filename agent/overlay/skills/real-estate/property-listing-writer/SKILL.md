---
name: property-listing-writer
description: "Write accurate, compliant property listings (sale or rent) for portals, social posts and flyers from facts and photos the user gives."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [real-estate, listing, copywriting, rental, property, flyer, fair-housing]
    related_skills: [comparable-market-analysis, rental-yield-calculator, docx-pdf-xlsx-generation, image-editing]
---

# Property listing writer

Use when the user wants listing copy for a home, flat, room or commercial unit to sell or let: portal descriptions, short social captions, a printable flyer, or a rewrite of an existing listing.

## 1. Ask for (once, then draft)
- Purpose (sale / long-term let / short-term let / room share), country and city (rules and units differ), target portal(s) and their character limits.
- Hard facts: address or area (how public it may be), price or rent and what it includes, size (m2 or sq ft), bedrooms, bathrooms, floor/lift, parking, outdoor space, year built/renovated, heating, energy rating (EPC/BER/HERS) if required locally, furnishing, availability date, deposit, pets, minimum term.
- Photos or a floor plan (optional), 3-5 things the owner loves about the place, nearby amenities with real walking times.
- Tone (plain, warm, premium) and language(s).
Do not invent facts. Anything unknown goes into a "To confirm" list, not into the copy.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,drafts} ~/synus/outputs/<slug>
cp <uploads> $P/raw/
command -v pandoc mogrify || echo "missing: ask the user before sudo -n apt-get install -y pandoc imagemagick"
(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q pillow   # photo resize / EXIF strip
# Ubuntu 24.04 blocks system pip (PEP 668). If uv is absent and venv creation fails, ask before `sudo -n apt-get install -y python3-venv`
```

## 3. Procedure
1. Write `$P/drafts/facts.md`: one line per fact with its source (user message, document, photo). Mark unverified items.
2. Check photos: strip EXIF GPS before any upload (`mogrify -strip raw/*.jpg` or Pillow `img.save(out, exif=b"")`), resize long edge to ~2048 px, note what each photo shows. Never edit photos to hide defects or add things that are not there (virtual staging only if labelled as such).
3. Draft, in this order:
   - Headline (<= 70 chars): type + key feature + area. No ALL CAPS, no "!!!".
   - Lead paragraph (2-3 sentences): who it suits and the strongest true benefit.
   - Room-by-room or feature bullets: concrete (sizes, orientation, storage), not adjectives.
   - Location: amenities with measured distances (check on a public map; say "approx.").
   - Terms block: price/rent, fees, deposit, availability, energy rating, council tax/HOA if known.
   - Call to action: how to book a viewing (the user's chosen channel only).
4. Variants: portal long form, 280-char social, 3-line SMS/WhatsApp teaser, flyer. Count characters (`wc -m`) against each portal limit.
5. Compliance pass (see Safety) and a plain-language pass: short sentences, no jargon, metric/imperial as local.
6. Flyer: Markdown to PDF with `pandoc drafts/flyer.md -o ~/synus/outputs/<slug>/flyer.pdf` (needs a PDF engine; else build HTML and print with headless Chromium if installed, or use `docx-pdf-xlsx-generation`).
7. Deliver `~/synus/outputs/<slug>/listing.md` with all variants, the "To confirm" list and the facts table.

## Definition of done
- Every claim in the copy traces to `facts.md`; unknowns listed, not guessed.
- Character limits met per channel; spelling checked (`aspell` if available).
- Photos EXIF-stripped; no exact address if the user wanted it hidden.
- Nothing posted anywhere: the user publishes, or approves each post explicitly.

## Pitfalls
- Size units and how area is measured (gross vs net, incl. balcony) vary by country; state the basis.
- "Walking distance", "quiet", "newly renovated" invite complaints if untrue; quantify or drop.
- Copy-pasting from older listings carries old prices, fees or wrong room counts.
- Portals reject contact details or links inside the description; put them in the proper fields.

## Safety
- Fair housing / anti-discrimination: never state or imply preference for or against race, religion, nationality, sex, family status, disability, age or other protected traits ("perfect for young professionals", "no kids", "Christian neighbourhood"). Describe the property, not the ideal tenant. Accessibility features may be described factually.
- No misleading claims (consumer protection and property misdescription rules); no fake urgency or fake competing offers.
- Publishing, posting or paying for portal placements needs the user's explicit approval. If a portal login is needed, use a vault label per SYNUS.md section 5 and the `website-login-with-vault-credentials` skill; never print the secret.
- Do not include tenants' or neighbours' personal data or identifiable people in photos without consent.
- Not legal advice: local disclosure requirements (energy certificates, licensing numbers, lead paint, flood risk) should be confirmed with a local agent or solicitor.
