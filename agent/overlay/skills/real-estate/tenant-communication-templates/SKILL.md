---
name: tenant-communication-templates
description: "Draft clear, lawful landlord-tenant letters and messages (welcome, rent reminder, repairs, entry notice, renewal, deposit) as reusable templates."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [real-estate, landlord, tenant, property-management, letters, templates, notices]
    related_skills: [property-listing-writer, rental-yield-calculator, email-automation, docx-pdf-xlsx-generation]
---

# Tenant communication templates

Use when a landlord or property manager wants messages to tenants: one-off letters, a reusable template set, or a mail-merge for several units. You draft; the user sends (or approves each send explicitly). Not legal advice: formal notices have jurisdiction-specific rules.

## 1. Ask for
- Jurisdiction (country + state/province/city): notice periods, entry rules, deposit schemes, rent-increase limits and required wording depend on it.
- Role (owner or agent), sender name, contact channel, office hours, emergency number.
- Units/tenants for merge: unit, tenant name(s), preferred language, contact channel, lease start/end, rent, due day, deposit scheme reference. Keep this file private.
- Which messages are needed (list below) and tone (friendly, neutral, firm).
- For a specific case: facts, dates, amounts, what was already said (paste previous messages).

## 2. Template set (default)
1. Welcome / move-in: keys, utilities, meter readings, bin days, how to report repairs, emergency contacts, inventory/check-in report deadline.
2. Rent reminder: friendly (before due), overdue (1st notice, neutral), and a "talk to us" option for hardship. No threats, no fees not in the lease.
3. Repair acknowledgement and scheduling: ticket number, expected window, contractor access, what the tenant should do meanwhile.
4. Notice of entry / inspection: date, time window, purpose, who attends, minimum notice per local law, how to reschedule.
5. Planned works / service interruption (water, power, lift).
6. Lease renewal offer and rent review: new terms, effective date, deadline to reply, reference to the lawful notice period and cap.
7. End of tenancy: move-out checklist, final inspection booking, meter readings, forwarding address, deposit return timeline and process.
8. Deposit deductions: itemised list with evidence (photos, invoices), how to dispute via the deposit scheme.
9. Complaint/noise or rule breach: factual, specific, references the lease clause, asks for a reply.
10. General announcements (building rules, contractor visits, holidays).

## 3. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{templates,data,out} ~/synus/outputs/<slug>
chmod 700 $P/data                        # tenant data is personal
(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q jinja2 python-docx   # merge + Word output; pandoc for PDF if installed
# Ubuntu 24.04 blocks system pip (PEP 668). If uv is absent and venv creation fails, ask before `sudo -n apt-get install -y python3-venv`
```

## 4. Procedure
1. Write each template as `templates/<nn>-<name>.md.j2` with front matter (`subject`, `channel`, `legal_check: yes/no`) and Jinja placeholders: `{{ tenant_name }}`, `{{ unit }}`, `{{ due_date }}`, `{{ amount }}`, `{{ landlord_name }}`, `{{ contact }}`. Plain language, short paragraphs, one clear request, date and reply deadline. Offer a short SMS version (<= 320 chars) where it fits.
2. Put tenant rows in `data/tenants.csv`. Render with a small script (save as `$P/render.py`, run from `$P` with `$P/.venv/bin/python render.py`):
   ```python
   import csv, pathlib, jinja2
   env = jinja2.Environment(loader=jinja2.FileSystemLoader("templates"), undefined=jinja2.StrictUndefined)
   t = env.get_template("02-rent-reminder.md.j2")
   for row in csv.DictReader(open("data/tenants.csv", encoding="utf-8")):
       pathlib.Path(f"out/{row['unit']}-rent-reminder.md").write_text(t.render(**row), encoding="utf-8")
   ```
   `StrictUndefined` fails on any missing field instead of sending "Dear ,".
3. Convert if needed: `pandoc out/x.md -o out/x.docx` or python-docx; PDF via `docx-pdf-xlsx-generation`.
4. Review every rendered message: names, unit, amounts, dates (weekday matches date), notice period meets local minimum, translation checked if a second language is used.
5. Deliver the template pack and rendered drafts to `~/synus/outputs/<slug>/` with a README listing which templates need a local legal check before use.
6. Sending: only after the user approves the exact recipients and text, via the channel they choose (see `email-automation`; mail account through a vault label per SYNUS.md section 5). Log what was sent and when in `$P/NOTES.md`, without message bodies containing personal data.

## Definition of done
- Requested templates exist, render with sample data without errors, and read cleanly aloud.
- Each formal notice has jurisdiction, notice period and a "confirm with local law" flag where unsure.
- Rendered drafts checked against the tenant file; nothing sent without explicit approval.

## Pitfalls
- Formal notices (eviction, termination, rent increase) often require prescribed forms, service methods and exact periods; a friendly letter may be legally void. Flag these for a professional.
- Wrong merge fields send one tenant's data to another. Check row-by-row before sending.
- Dates and currency formats differ by locale; spell out the month.
- Emotional or accusatory language escalates disputes; stick to facts, dates and the lease clause.

## Safety
- Never draft harassment, threats, retaliatory notices, illegal lockouts, utility shut-offs or entry without lawful notice. Decline and explain the lawful route.
- Fair housing: same rules and tone for every tenant; no references to protected characteristics.
- Tenant data is personal: keep it in `data/` (mode 700), only fields the task needs, never in public repos or URLs; mask bank details.
- Ask before sending any message, posting notices publicly, or contacting third parties (guarantors, employers, debt collectors).
- Never print the user's mail or portal passwords; use vault labels only.
- Not legal advice; recommend a local solicitor/attorney or tenancy advice service for disputes, evictions and deposit claims.
