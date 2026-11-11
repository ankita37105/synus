---
name: email-campaign
description: "Plan and write an email campaign or nurture sequence with subject lines, segmentation, deliverability and compliance; never mass-send without approval."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [marketing, email, newsletter, nurture, deliverability]
    related_skills: [landing-page-copy, social-content-calendar]
---

# Email campaign

## Rules before anything is sent
- Write and review first; sending is a user decision. Sending email on the user's behalf is always `ask_first` (see SYNUS.md). Show the exact recipients count, sender, subject and body, and wait for approval.
- Only email people who opted in or have a clear existing relationship. No purchased lists, no scraped addresses, no spam. Every marketing email needs: sender identity, physical address (CAN-SPAM), working unsubscribe link/header (`List-Unsubscribe`), honest subject lines (GDPR/CASL apply by recipient region).
- Use the user's own ESP (Mailgun, SES, Postmark, Brevo, etc.) with credentials from the Env vault, not a personal inbox blast.

## Plan
1. Goal + one metric (reply, click, purchase, booking). Audience segment and what they know.
2. Sequence map (typical nurture, 5 emails over ~14 days): welcome/value -> problem story -> proof/case -> objection handling -> offer with deadline (real) -> last-chance/feedback.
3. Per email: purpose, subject (3 variants, under 50 chars, no ALL CAPS or spammy words), preview text, body (under 150 words, one CTA, plain-language, personal tone), plain-text version, send timing.

## Quality bar
One idea and one link goal per email; the first line earns the open; mobile-readable (single column, 16px+); links tracked with UTM (`utm_source=email&utm_campaign=<slug>`); alt text on images; test render by sending to the user's own address.

## Deliverability checklist
SPF, DKIM, DMARC pass for the sending domain (`dig +short TXT <domain>`, `dig +short TXT _dmarc.<domain>`); warm up new domains slowly; remove bounces and non-engagers; keep complaint rate under 0.1%.

## Deliver
`~/synus/outputs/<slug>/email-sequence.md` with the map, all copy, segment definition, send schedule, success metric and a results review plan. After sending (if approved), report opens/clicks/replies truthfully and propose one change.
