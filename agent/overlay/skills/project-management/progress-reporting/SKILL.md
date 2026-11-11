---
name: progress-reporting
description: "Report progress and results to the user: short step titles during work, a decisive final summary with paths, URLs, verification and open items."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [reporting, communication, status, summary]
    related_skills: [plan-and-execute]
---

# Progress reporting

## During work
- One-line step titles, past tense, outcome-focused: "Database schema created", "Checkout flow passing E2E", "Deployed to https://...". No filler, no tool narration.
- Milestones every meaningful step; for long jobs a heartbeat at least every 10-15 minutes with percent or counts ("Crawled 120/400 pages").
- Surface blockers immediately with what you need: "Blocked: need the Stripe test key in Settings -> Env (label `stripe-test`)".
- Ask for approval with the exact action, why, risk, and the default if no answer.

## Final summary template
```
Result: <one sentence: done / partly done / failed, and what exists now>
Delivered:
- <thing>: <absolute path or URL>  (verified: <how, one line>)
How to use / run: <1-3 lines or commands>
Open items: <decisions, credentials, costs, follow-ups needed from the user>
Notes: <risks, assumptions, things I did not check>
Next: <one recommended step>
```

## Rules
- Lead with the outcome. Short. A reader skimming for 10 seconds must know if it worked.
- Evidence over assertion: test counts, status codes, file sizes, checksums.
- Be explicit about failures and partial results; never say "should work" for something you did not run.
- Give absolute paths and full URLs. Include port and service names for anything running.
- Never include secrets, tokens, or private data in a report.
- For recurring jobs report only changes and problems ("no change" gets one line or nothing, depending on user preference).
