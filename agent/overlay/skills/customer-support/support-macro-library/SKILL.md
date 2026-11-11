---
name: support-macro-library
description: "Build a tested library of reusable support reply macros (canned responses) with placeholders, tone rules and import files for the helpdesk."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [customer-support, macros, canned-responses, helpdesk, templates, tone, jinja2]
    related_skills: [ticket-triage-and-tagging, faq-and-help-center-builder, refund-and-escalation-policy-draft, order-email-templates, translation-and-localization]
---

# Support macro library

Use when the user wants canned replies / macros / saved responses for email, chat or a helpdesk (Zendesk, Freshdesk, Help Scout, Crisp, Gmail templates), or wants existing ones cleaned up, made consistent, or translated.

## 1. Ask for (once, then proceed with defaults)
- Product/business in one line, support channels (email, chat, social), languages.
- Brand voice: 3 adjectives (default: friendly, clear, brief), sign-off, use of first names, emoji yes/no.
- Existing material: old macros, policy pages (refunds, shipping, SLAs), FAQ, and an export of 50-500 recent resolved tickets if available (CSV/JSON, personal data is fine to process locally but stays private).
- Target helpdesk, so you can produce the right import format. Default: CSV + Markdown.
- Facts macros must not invent: refund window, shipping times, support hours, contact links. If unknown, leave a visible `{{TODO_...}}`.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,macros,build} ~/synus/outputs/<slug>
cp <uploads> $P/raw/ && chmod 600 $P/raw/*     # ticket exports contain customer data
cd $P && git init -q && printf 'raw/\nbuild/\n' > .gitignore
uv init --no-readme -q && uv add jinja2 pyyaml   # or: python3 -m venv .venv && .venv/bin/pip install jinja2 pyyaml  (Ubuntu 24.04 blocks pip --user, PEP 668)
```

## 3. Procedure
1. Find what to cover. If tickets exist, count top intents: subject/first-message keywords, existing tags (`ticket-triage-and-tagging` can do this). Aim for macros that cover ~80% of volume; typical set is 20-40. Always include: greeting/ack, need-more-info, bug acknowledged, fixed/resolved, refund approved, refund denied (policy-based), shipping delay, account/password help, cancellation, angry-customer de-escalation, escalated-to-team, closing/no-reply follow-up.
2. One YAML file per macro in `macros/<category>/<id>.yaml`:
   ```yaml
   id: refund-approved
   title: "Refund approved"
   category: billing
   tags: [refund, billing]
   when_to_use: "Order within refund window, policy conditions met."
   do_not_use: "Chargeback already opened; route to billing lead."
   placeholders: [customer_first_name, order_id, amount, days_to_arrive, agent_name]
   actions: {set_status: solved, add_tags: [refund_done]}
   body: |
     Hi {{ customer_first_name }},
     I've refunded {{ amount }} for order {{ order_id }}. It usually shows on your statement within {{ days_to_arrive }} business days.
     ...
     {{ agent_name }}
   ```
3. Writing rules: answer first, then steps; one ask per message; numbered steps for anything > 2 actions; no blame ("it looks like" not "you did"); no promises the policy does not make; plain language at ~grade 8 (`uv add textstat` to check `flesch_kincaid_grade`); under ~120 words for chat, ~200 for email. Placeholders in `{{ snake_case }}` only.
4. Render and lint every macro with sample values, failing on unknown variables:
   ```python
   import yaml, glob, jinja2
   env = jinja2.Environment(undefined=jinja2.StrictUndefined)
   sample = {"customer_first_name": "Sam", "order_id": "A1001", "amount": "$20.00", "days_to_arrive": 5, "agent_name": "Alex"}
   for f in sorted(glob.glob("macros/**/*.yaml", recursive=True)):
       m = yaml.safe_load(open(f))
       missing = set(m["placeholders"]) - sample.keys()
       assert not missing, (f, missing)
       out = env.from_string(m["body"]).render(**sample)
       if "TODO" in out:
           print("TODO left in", f)
       open(f"build/{m['id']}.txt", "w").write(out)
   ```
   Also check: unique ids, every placeholder used in the body is declared, no URLs that 404 (`curl -s -o /dev/null -w '%{http_code}' <url>`), no hard-coded prices or dates that will go stale.
5. Export for the helpdesk: `build/macros.csv` (title, category, tags, body), `build/macros.md` (human-readable catalogue with when/when-not), and the helpdesk's format if it has one (most accept CSV import or an API; look up the current docs rather than guessing field names). Convert placeholder syntax to the helpdesk's own (e.g. `{{ticket.requester.first_name}}`) with a mapping table, not ad-hoc edits.
6. Translations (if asked): translate bodies only, keep placeholders untouched, and have a native speaker review; see `translation-and-localization`.
7. Commit, copy `macros.md` + `macros.csv` to `~/synus/outputs/<slug>/`.

## 4. Definition of done
- Every macro renders with StrictUndefined; zero unknown placeholders; remaining `TODO`s listed for the user.
- Catalogue lists id, title, when to use, when not to use, tags/actions for each macro.
- Top ticket intents (if data was given) each map to at least one macro; coverage % stated.
- Facts (windows, times, links) match the user's policy pages, with the source noted.

## Pitfalls
- Macros that sound robotic: vary the opening, use the customer's own words for the issue, keep one human sentence.
- Copying old macros that contradict current policy. Diff them against the policy, flag conflicts.
- Placeholder syntax differs per helpdesk; a wrong one sends `{{ order_id }}` literally to customers.
- Over-long macros used for chat. Keep a short variant.

## Safety
- Ticket exports contain personal data: keep `raw/` mode 600, out of git, and never paste customer details into outputs or examples (use fake sample values).
- Do not upload or activate macros in a live helpdesk, or send any reply, without asking first. If a helpdesk login is needed, use a vault label per SYNUS.md section 5 and never print it.
- Do not write macros that mislead customers (fake urgency, hiding cancellation, promising refunds the policy does not allow). Legal or regulated wording (warranties, consumer rights) is informational, not legal advice; recommend review by a qualified professional.
