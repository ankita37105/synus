---
name: cold-email-sequence
description: "B2B outbound sales prospecting: a multi-step cold outreach sequence to leads/prospects at companies (first touch plus nudges) that books meetings and complies with CAN-SPAM, GDPR and CASL. Draft only, send only with approval."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [sales, outreach, cold-email, email-sequence, compliance, can-spam, gdpr, deliverability]
    related_skills: [lead-research-and-qualification, email-campaign, landing-page-copy, crm-data-cleanup-csv, scheduled-job-design]
---

# Cold email sequence (opt-in friendly and compliant)

Use when the user wants first-touch and follow-up emails to business prospects. Default deliverable is drafts plus a merge-ready CSV for the user's own email tool. Sending on the user's behalf is always ask-first (SYNUS.md section 7), small volume, and one-to-one in style. Not legal advice; rules vary by country.

## 1. Ask for
- Offer in one sentence, proof (customer result, case study link), price anchor if any, and the one action wanted (reply, 15-min call, demo link).
- Sender: real name, title, company, physical postal address (legally required in the US), reply-to address, sending domain.
- Lead list (CSV) with a lawful basis per region: B2B legitimate interest (EU/UK, documented), existing relationship or conspicuously published business address (Canada CASL implied consent), or explicit opt-in. Exclude anyone without a basis.
- Suppression list (unsubscribes, bounces, do-not-contact) and existing customers to skip.
- Tone, language, and how many follow-ups (default 3 touches over ~12 days, then stop).

## 2. Write the sequence
Put drafts in `~/synus/projects/<slug>/sequence/` as `01-intro.md`, `02-followup.md`, `03-breakup.md`, each with `Subject:`, body, and merge fields in `{{double_braces}}` that match CSV headers exactly.
- Email 1 (day 0): 60-120 words. A specific reason for writing to them (cite the trigger from lead research), one concrete benefit with proof, one low-friction ask. Plain text, no images or attachments, at most one link.
- Email 2 (day 3-4): new value (a short insight, a relevant example), same thread, 40-80 words.
- Email 3 (day 9-12): polite close ("should I stop here?"), 30-60 words. After that, stop.
- Every email: honest subject (no fake "Re:"/"Fwd:", no false urgency), sender identity, postal address, and a clear opt-out line ("Reply 'no thanks' and I will not email again" plus a working unsubscribe link if the tool supports it). Honor opt-outs within 10 business days (CAN-SPAM) and immediately in practice.
- Personalize with facts from public business sources only. No flattery from personal social media, no pretend familiarity.
- Run a spam-word and length check:
  ```bash
  for f in sequence/*.md; do echo "$f $(wc -w < $f) words"; grep -niE 'free!!|guarantee|act now|risk[- ]free|100%|\$\$\$|click here' "$f"; done
  ```

## 3. Merge and review
```bash
cd ~/synus/projects/<slug> && python3 - <<'PY'
import csv, re, pathlib
leads = list(csv.DictReader(open("leads.csv", newline="", encoding="utf-8")))
supp = {l.strip().lower() for l in open("suppression.txt", encoding="utf-8") if l.strip()} if pathlib.Path("suppression.txt").exists() else set()
tpl = pathlib.Path("sequence/01-intro.md").read_text(encoding="utf-8")
fields = set(re.findall(r"{{(\w+)}}", tpl)); out = pathlib.Path("preview"); out.mkdir(exist_ok=True)
ok = [l for l in leads if l.get("email") and l["email"].lower() not in supp]
for i, l in enumerate(ok[:5]):
    missing = [f for f in fields if not l.get(f)]
    body = re.sub(r"{{(\w+)}}", lambda m: l.get(m.group(1), "[MISSING]"), tpl)
    (out / f"{i+1}.txt").write_text(body, encoding="utf-8"); print(l["email"], "missing:", missing)
print(len(ok), "sendable of", len(leads))
PY
```
Show the user 3-5 rendered previews and the sendable count. Fix any `[MISSING]` before anything goes out.

## 4. Sending (only after explicit approval)
- Preferred: hand the CSV and templates to the user's own tool (Gmail/Outlook mail merge, their ESP or CRM sequence feature) so unsubscribes and bounces are tracked there.
- If the user asks Synus to send: use their SMTP login from a vault label (SYNUS.md section 5; password from env or file inside the script, never argv), Python `smtplib` with STARTTLS, a scheduled job (`scheduled-job-design`) that sends at most ~20-50/day per mailbox, randomized 1-5 min gaps, business hours in the recipient's timezone, stops a contact on any reply, bounce or opt-out, and logs `timestamp,email,step,status` (no message bodies with secrets) to `~/synus/logs/<slug>-outreach.log`.
- Check deliverability first: SPF, DKIM, DMARC on the sending domain (`dig +short TXT <domain>`, `dig +short TXT _dmarc.<domain>`), and prefer a warmed secondary domain. Tell the user the exact DNS records needed; do not change DNS yourself.

## Definition of done
- 2-4 emails drafted, each under 120 words, with sender identity, postal address and opt-out.
- Every recipient has a recorded lawful basis; suppression list applied; previews approved by the user.
- If sending: approval recorded in NOTES.md, daily cap enforced, reply/opt-out handling tested with the user's own address first.

## Pitfalls
- Purchased or scraped lists: high bounce rates, spam traps, and usually no lawful basis. Refuse to send to them; offer to build a clean list via `lead-research-and-qualification`.
- Guessed email patterns hurt sender reputation. Verify only by sources, not by SMTP probing.
- Links with tracking redirects, image pixels and HTML templates lower deliverability for cold mail.
- Follow-ups that ignore a reply look automated; always stop the sequence for anyone who answered.
- Sending from the main company domain risks its reputation.

## Safety
- No deception: no fake personas, fake threads, impersonation, or misleading claims about results. No mass spam (SYNUS.md section 10).
- Laws to respect (informational, not legal advice): US CAN-SPAM, EU/UK GDPR + PECR/ePrivacy (B2C cold email to individuals generally needs consent), Canada CASL (strict consent rules), Australia Spam Act. When unsure, recommend the user check with counsel.
- Never print SMTP passwords or API keys; never commit them; never paste them into logs.
- Ask before sending any email, before using paid ESP/enrichment APIs, and before enrolling more contacts than approved.
