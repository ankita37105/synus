---
name: itinerary-builder
description: "Build a realistic day-by-day trip itinerary with travel times, opening hours, map links and a calendar (.ics) export."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [travel, itinerary, trip, trip-planning, travel-plan, vacation, day-by-day, schedule, ics, calendar, maps, openstreetmap]
    related_skills: [budget-trip-planner, visa-and-document-checklist, packing-list-generator, web-research-report, source-verification, docx-pdf-xlsx-generation]
---

# Itinerary builder

Use when the user wants a plan for a trip: which days go where, what to do each day, how to get between places, and a file they can carry (PDF/markdown) or import into a calendar (.ics). For money planning use `budget-trip-planner`; for entry rules use `visa-and-document-checklist`.

## 1. Ask for (once, then proceed with sensible defaults)
- Destinations (or "suggest"), exact dates or number of days, arrival/departure airports or stations and times if booked.
- Travellers: count, ages (kids, seniors), mobility limits, diet, interests (food, museums, hiking, nightlife), pace (relaxed / normal / packed).
- Fixed commitments: booked hotels, tours, flights, meetings. Base home timezone.
- Transport preference: public transit, rental car, walking, budget level.
- Output wanted: markdown/PDF, .ics, shareable map list.
Do not ask for passport numbers, booking passwords or payment details. If the user wants bookings pulled from a site, use a vault label per SYNUS.md section 5 and the `website-login-with-vault-credentials` skill, and ask first.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{research,work} ~/synus/outputs/<slug>
cd $P && git init -q 2>/dev/null; printf '# %s trip\n' "<slug>" > README.md; touch NOTES.md
command -v pandoc || echo "pandoc missing: sudo -n apt-get install -y pandoc (ask first) or deliver markdown/HTML"
```
Everything needed is free: OpenStreetMap Nominatim (geocoding), OSRM public demo or straight-line estimates (travel times), Wikivoyage (destination overviews), official tourism and venue sites (hours, prices). No paid API keys.

## 3. Procedure
1. Draft the skeleton: one row per day with base city, night's lodging, and any fixed items. Put arrival and departure days as light days (jet lag, check-in/out). Write it to `work/itinerary.json` (format below).
2. Research each place: read the Wikivoyage page and the official site for every attraction. Record opening days/hours, closure days (many museums close Monday or Tuesday), need for timed tickets, and the source URL with access date in `research/sources.md`. Respect robots.txt and rate limits (see `web-scraping-respectful`).
3. Geocode places (1 request/second max, with a real User-Agent, per the Nominatim usage policy):
   ```bash
   curl -s -A "synus-itinerary/1.0 (contact: user)" "https://nominatim.openstreetmap.org/search?format=json&limit=1&q=$(python3 -c 'import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))' 'Louvre Museum, Paris')" | python3 -m json.tool | head -20
   ```
4. Estimate travel time between consecutive stops: OSRM demo (`https://router.project-osrm.org/route/v1/driving/<lon1>,<lat1>;<lon2>,<lat2>?overview=false`, light use only) or straight-line distance with a factor (walk 4.5 km/h x1.3; city transit ~15-20 km/h door to door). For trains/ferries check the operator's timetable site and cite it.
5. Fill each day: 2-4 main items for "normal" pace (1-2 relaxed, 4-5 packed), grouped by neighbourhood to avoid zig-zags, meals near where the user will be, a buffer of 30-60 min per transfer, and one rain/backup option per day.
6. Validate and export with the helper script (stdlib only):
   ```bash
   python3 <skill_dir>/scripts/itinerary_tool.py check work/itinerary.json        # overlaps, travel gaps, closed days, empty days
   python3 <skill_dir>/scripts/itinerary_tool.py md   work/itinerary.json > ~/synus/outputs/<slug>/itinerary.md
   python3 <skill_dir>/scripts/itinerary_tool.py ics  work/itinerary.json > ~/synus/outputs/<slug>/itinerary.ics
   ```
   Fix every warning or explain it in the notes. PDF: `pandoc itinerary.md -o itinerary.pdf` (needs a TeX engine) or use `docx-pdf-xlsx-generation`.
7. Add an "Essentials" section: emergency number, embassy/consulate link, local transit card, tipping norms, time zone, plug type, and a pointer to the visa checklist. Each fact with a source.
8. Deliver: `itinerary.md`/PDF, `itinerary.ics`, and a list of OpenStreetMap links (`https://www.openstreetmap.org/?mlat=<lat>&mlon=<lon>#map=17/<lat>/<lon>`) per day.

## In Synus cloud (no shell)
No curl, Python, pandoc or `itinerary_tool.py`: skip step 2 and the shell commands in steps 3 and 6. Instead:
- Hours/closures: `web_search` + `fetch_url` on official and Wikivoyage pages; note URL and access date.
- Geocode: `fetch_url` `https://nominatim.openstreetmap.org/search?format=json&limit=1&q=<place, city, country, URL-encoded>` (one place per call, keep calls few, check `display_name`). Estimate travel times with the speeds in step 4, or one `fetch_url` to the OSRM URL.
- Do the `check` step by hand: no overlapping times, transfer gaps >= travel time, nothing on a closure day, lodging every night.
- Deliver with `create_file`:
  - `kind=md` itinerary: title, trip summary (dates, bases, pace, assumptions), then `## Day N - Weekday YYYY-MM-DD - Base` with a table `Time | What | Where (OSM link) | Notes/booking`, a meals line and a backup option; then Essentials and Sources. `kind=pdf` or `kind=docx` with the same Markdown if asked.
  - Calendar: `kind=txt`, file name `itinerary.ics`, content = complete iCalendar text: `BEGIN:VCALENDAR`, `VERSION:2.0`, `PRODID:-//Synus//Itinerary//EN`, one `BEGIN:VEVENT`...`END:VEVENT` per item with `UID` (unique, e.g. `d1-i2@synus`), `DTSTAMP:YYYYMMDDTHHMMSSZ`, `DTSTART;TZID=<zone>:YYYYMMDDTHHMMSS`, `DTEND;TZID=...`, `SUMMARY`, `LOCATION`, optional `DESCRIPTION` (escape `,` and `;` with `\`), then `END:VCALENDAR`. Tell the user to rename to `.ics` if the download keeps `.txt`.
  - Optional `kind=csv` of all items (`date,start,end,title,location,lat,lon,notes`).

## itinerary.json format
```json
{"title": "Paris & Lyon", "timezone": "Europe/Paris",
 "days": [{"date": "2026-05-04", "base": "Paris", "lodging": "Hotel X",
   "items": [{"start": "10:00", "end": "12:30", "title": "Louvre", "location": "Louvre Museum, Paris",
              "lat": 48.8606, "lon": 2.3376, "closed_weekdays": ["Tue"], "booking": "timed ticket", "notes": "", "source": "https://www.louvre.fr"}]}]}
```
`closed_weekdays` uses Mon..Sun. Times are local to `timezone`; the .ics uses TZID so calendars convert correctly.

## Definition of done
- Every day has lodging (or "travel night"), no overlapping items, and transfer gaps at least the estimated travel time; `check` reports no unexplained warnings.
- No item falls on a known closure day; every opening-hours or price claim has a source URL and access date.
- Pace matches what the user asked; arrival/departure days are light; each day has a backup option.
- `.ics` imports cleanly (test: `python3 -c "import sys;d=open(sys.argv[1]).read();assert d.startswith('BEGIN:VCALENDAR') and d.count('BEGIN:VEVENT')==d.count('END:VEVENT')" itinerary.ics`).
- Summary lists files, assumptions (travel speeds, pace) and what the user must still book.

## Pitfalls
- Hours change seasonally and on public holidays; check the official site for the actual dates, not a blog. Flag anything you could not verify.
- Time zones: flights crossing zones and DST changes during the trip. Keep times local per day; note the zone change.
- Over-packed days. Real visits take longer than "average visit time" plus queues and security.
- Geocoding ambiguity ("Springfield"): always include city and country, check the result's display name.
- Public OSRM/Nominatim are rate-limited demo services; cache results in `work/geo_cache.json`, never loop on them.

## Safety
- Do not book, pay, reserve, or cancel anything without explicit approval for that exact action and cost.
- Travel safety advisories: link the user's own government advisory page; do not downplay or invent risks.
- Keep personal data (names, passport details, booking codes) out of shared files and URLs; outputs under `~/synus/outputs/<slug>/` only.
- Never print vault secrets; refer to logins by label.
