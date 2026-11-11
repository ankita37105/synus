---
name: packing-list-generator
description: "Generate a trip-specific packing list from weather forecast/climate, activities, length and airline rules, as a printable checklist."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [travel, packing, checklist, weather, open-meteo, luggage]
    related_skills: [itinerary-builder, visa-and-document-checklist, budget-trip-planner, docx-pdf-xlsx-generation]
---

# Packing list generator

Use when the user wants to know what to pack for a trip. Base the list on real weather data for the dates and places, the planned activities, trip length, laundry access and luggage limits, not a generic template.

## 1. Ask for (once, then proceed with sensible defaults)
- Places and dates (or reuse `itinerary.json` from `itinerary-builder`), travellers (adults, kids, babies).
- Activities: city, beach, hiking, skiing, business meetings, formal events, religious sites (dress codes).
- Luggage: carry-on only or checked, airline(s) and fare class (for weight/size limits), laundry access.
- Special needs: medications, CPAP, baby gear, mobility aids, contact lenses, work laptop.
Defaults: carry-on plus personal item, laundry once a week, no formal events.

## 2. Weather data (free, no key)
Open-Meteo: forecast up to ~16 days ahead, and historical archive for climate normals further out.
```bash
# geocode
curl -s "https://geocoding-api.open-meteo.com/v1/search?name=Kyoto&count=1" | python3 -m json.tool | grep -E '"(name|latitude|longitude|country)"'
# forecast (trip within ~16 days)
curl -s "https://api.open-meteo.com/v1/forecast?latitude=35.01&longitude=135.77&daily=temperature_2m_max,temperature_2m_min,precipitation_probability_max,uv_index_max&timezone=auto"
# climate proxy (trip further out): same calendar dates over the last 5 years
for y in 2021 2022 2023 2024 2025; do
  curl -s "https://archive-api.open-meteo.com/v1/archive?latitude=35.01&longitude=135.77&start_date=$y-04-01&end_date=$y-04-07&daily=temperature_2m_max,temperature_2m_min,precipitation_sum&timezone=auto" > /tmp/wx-$y.json; sleep 1
done
python3 - <<'PY'
import json,glob,statistics as s
mx,mn,rain=[],[],[]
for f in glob.glob('/tmp/wx-*.json'):
    d=json.load(open(f))['daily']; mx+=d['temperature_2m_max']; mn+=d['temperature_2m_min']; rain+=d['precipitation_sum']
print(f"max {s.mean(mx):.0f}C (up to {max(mx):.0f}), min {s.mean(mn):.0f}C (down to {min(mn):.0f}), rainy days {sum(r>1 for r in rain)/len(rain):.0%}")
PY
```
Say which you used (forecast vs 5-year history) and that conditions can differ.

## 3. Procedure
1. Project: `P=~/synus/projects/<slug>; mkdir -p $P/work ~/synus/outputs/<slug>`.
2. Pull weather for each base and date range; note min/max, rain chance, UV, wind, altitude (mountains are colder).
3. Compute clothing quantities: days until laundry = min(trip days, laundry interval); underwear/socks = that + 1; tops = ceil(that / 1.5); bottoms 2-3; one warm layer when min < 15C; insulated jacket + hat + gloves when min < 5C; rain shell when rain days > 20%; sun hat + SPF when UV >= 6.
4. Add activity sets (hiking: boots, daypack, water 2 L, first-aid, headlamp, map offline; beach: swimwear x2, reef-safe sunscreen where required; business: outfit per meeting day; religious sites: covered shoulders/knees).
5. Always-include core: documents (link to the `visa-and-document-checklist` output; passport, copies stored separately, insurance details, booking confirmations offline), money (two cards, some local cash), electronics (phone, charger, plug adapter for the destination's plug type with source, power bank in carry-on), toiletries (liquids in 100 ml containers for carry-on where that rule applies), medications in original packaging with prescription copy.
6. Check rules from official sources and cite them: the airline's baggage page (size/weight), the airport/security authority's liquids and battery rules (power banks and spare lithium batteries in carry-on only, typical Wh limits), destination import restrictions (food, medications, drones, e-cigarettes are banned in some countries).
7. Output a grouped checklist `~/synus/outputs/<slug>/packing-list.md` with checkboxes (`- [ ]`), quantities, per-traveller columns if several people, a "buy there / skip" section, and a weather summary line at the top. Printable PDF via `pandoc` or `docx-pdf-xlsx-generation` if asked.

## Definition of done
- Weather basis stated (source, forecast or historical, dates) and reflected in the clothing list.
- Quantities derived from trip length and laundry, not guessed; every planned activity has its gear.
- Luggage limits and battery/liquid rules cited from the airline or security authority; items that violate them are flagged.
- Documents and medications sections present; list is a checkbox markdown file in outputs.

## Pitfalls
- Forecasts beyond ~7-10 days are unreliable; past ~16 days use historical data and say so.
- Multi-stop trips: pack for the coldest and wettest stop, layer rather than duplicate.
- Low-cost carriers often have stricter carry-on limits than the user expects; check the exact fare.
- Some medications legal at home are controlled elsewhere; point to the destination's official guidance and suggest asking a doctor or pharmacist.
- Open-Meteo is free for non-commercial use with fair-use limits: a few calls per plan, `sleep 1` between them, cache results.

## Safety
- Medical items are informational; do not recommend dosages; suggest a doctor or travel clinic for vaccines and prescriptions.
- Do not suggest packing items that are prohibited at the destination or on the aircraft.
- Do not order or buy anything without explicit approval of the item and total.
- Never print vault secrets; refer to logins by label. Keep personal details off shared lists.
