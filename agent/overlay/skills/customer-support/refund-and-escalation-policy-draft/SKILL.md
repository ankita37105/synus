---
name: refund-and-escalation-policy-draft
description: "Draft a clear refund/returns policy plus an internal escalation matrix (tiers, triggers, SLAs, approval limits) for a support team."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [customer-support, refund-policy, returns, escalation, sla, policy, operations]
    related_skills: [support-macro-library, ticket-triage-and-tagging, faq-and-help-center-builder, privacy-policy-and-terms-generator, contract-drafting-assistant, docx-pdf-xlsx-generation]
---

# Refund and escalation policy draft

Use when the user needs a customer-facing refund / returns / cancellation policy, an internal escalation process (who handles what, how fast, who can approve how much), or wants an existing policy reviewed for clarity and consistency. This produces a draft for the user to review; it is not legal advice.

## 1. Ask for (once, then proceed with defaults)
- Business type (physical goods, digital goods, SaaS subscription, services, marketplace), countries/states they sell to, and sales channels (own site, Stripe, app stores, Amazon, Etsy).
- Current policy text, terms of service, payment processor and platform rules they must follow (app stores and marketplaces have their own refund rules).
- Commercial choices only the user can make: refund window (e.g. 14/30 days), condition rules, who pays return shipping, restocking fees, partial refunds/proration, store credit vs refund, non-refundable items, free-trial and cancellation terms.
- Team shape: support tiers (L1 agents, L2 specialists, owner/manager), hours, time zones, and approval limits (e.g. L1 up to $50, L2 up to $500, owner above).
- Ticket data or a tag report (`ticket-triage-and-tagging`) to size common refund reasons, if available.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,drafts} ~/synus/outputs/<slug>
cp <uploads> $P/raw/ && chmod 600 $P/raw/*
cd $P && git init -q && printf 'raw/\n' > .gitignore
command -v pandoc || echo "pandoc missing: ask before 'sudo -n apt-get install -y pandoc', or use python-docx"
```
Write drafts in Markdown; convert with `pandoc drafts/refund-policy.md -o ~/synus/outputs/<slug>/refund-policy.docx` (or `uv add python-docx`, see `docx-pdf-xlsx-generation`). Track revisions in git so the user can see what changed.

## 3. Procedure
1. Research constraints (cite sources, with dates checked): consumer-law minimums for the user's markets, for example EU/UK 14-day withdrawal rights for distance sales and their exceptions for digital content and custom goods, statutory warranty/guarantee rights that a policy cannot remove, US state rules on posting refund policies, auto-renewal/cancellation rules, and the payment processor's and platforms' refund and chargeback rules. Use official government or regulator pages (`web-research-report`, `source-verification`). Mark anything you could not verify.
2. Customer-facing policy (`drafts/refund-policy.md`), plain language, ~grade 8, headings customers scan for:
   - Summary box: window, how to request, how long refunds take, who pays shipping.
   - Eligibility and exceptions (with reasons), condition requirements, proof needed.
   - How to request (exact steps and contact), timelines for review and money arriving, refund method (original payment method by default).
   - Subscriptions: cancellation steps (as easy as signing up), proration, trials, renewals reminders.
   - Damaged/wrong/late items, warranty/faulty goods (statutory rights stated as unaffected), digital goods, gift cards, sale items.
   - Chargebacks: ask customers to contact you first, without threatening or discouraging their legal rights.
   - Effective date, version, and how changes are announced.
3. Internal escalation matrix (`drafts/escalation-matrix.md` + `.csv`/`.xlsx`): rows = triggers, columns = tier, owner, response SLA, resolution target, approval limit, required info, customer message (link a macro id).
   Typical triggers: refund above L1 limit; repeat refund requester; chargeback or fraud signal; legal threat or regulator complaint; security/account-takeover; privacy/data request; safety issue or injury; public complaint (social/reviews) or press; VIP/enterprise customer; outage affecting many customers; abusive customer.
   Add: handoff template (summary, customer impact, what was tried, deadline), after-hours rule, and "who decides when the policy is silent".
4. Decision tree for agents (`drafts/refund-decision-tree.md`): yes/no questions in order (within window? item condition? exception category? amount vs limit? fraud signals?) ending in approve / partial / store credit / deny with macro / escalate. Keep it to one screen; optional Mermaid flowchart.
5. Consistency check: every number in the policy matches the matrix, the decision tree, macros (`support-macro-library`) and the FAQ (`faq-and-help-center-builder`). `grep -rnE '[0-9]+ ?(days|business days|hours|%|\$)' drafts/` and reconcile.
6. Deliver to `~/synus/outputs/<slug>/`: policy (md + docx), matrix (xlsx), decision tree, a one-page "changes and open decisions" list, and a list of sources with dates.

## 4. Definition of done
- All commercial choices are the user's, or are clearly marked defaults/`TODO` for them to confirm.
- Policy readable in under 3 minutes, with a summary at the top; no internal jargon.
- Matrix covers every trigger above that applies, with an owner and SLA per row; approval limits are explicit.
- Numbers consistent across policy, matrix, decision tree, macros and FAQ.
- Legal-constraint notes cite sources and carry a "not legal advice, have a qualified lawyer review before publishing" line.

## Pitfalls
- Promising "no refunds ever": unlawful in many markets for faulty goods or distance sales; flag it.
- Policy says one window, the checkout page or app store listing says another.
- Burying cancellation steps or making them harder than sign-up (regulators target this).
- Escalation paths with no named owner or no after-hours rule.
- Copying a competitor's policy verbatim: copyright and fit issues; write original text.

## Safety
- Not legal advice. Consumer law differs by country/state and changes; recommend review by a qualified lawyer before publishing, especially for multi-country sales.
- Do not publish the policy, change site/checkout text, or issue/deny real refunds without the user's explicit approval. Never move money or change payment-processor settings.
- No deceptive or coercive terms (hidden fees, fake deadlines, waiving statutory rights, punishing customers for chargebacks or reviews).
- Ticket and customer data stay private (mode 600, anonymized in drafts). Any admin login comes from a vault label and is never printed.
