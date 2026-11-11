---
name: social-content-calendar
description: "Build a 2-4 week social media content calendar with pillars, post drafts per platform, and a measurement plan; drafts only unless approved."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [marketing, social, content-calendar, linkedin, x, instagram]
    related_skills: [landing-page-copy, competitor-research, email-campaign]
---

# Social content calendar

## Rules
Posting publicly is `ask_first`: produce drafts and a schedule; publish only with approval and only to accounts the user owns (logins via the vault). No fake accounts, bought engagement, or mass auto-DMs. Follow each platform's automation rules.

## Steps
1. **Brief**: brand voice, audience, goal (leads, awareness, community), platforms (pick 1-2 where the audience is), posting capacity per week, what proof/assets exist.
2. **Pillars (3-4)**: e.g. educate (how-tos), proof (results, stories), behind-the-scenes, opinion/news, offer (max 1 in 5 posts).
3. **Research**: top posts of 3 competitors/peers (what format and hooks win), trending topics in the niche, relevant dates/events.
4. **Calendar**: table with date, platform, pillar, format (text, carousel, short video script, poll, thread), hook, draft, CTA, asset needed, link (UTM-tagged).
   Cadence defaults: LinkedIn 3/week, X 5-7/week, Instagram 3/week + stories. Quality over volume.
5. **Drafts**: hook in the first line (specific number, claim, or question); one idea per post; no hashtags walls (1-3 relevant); end with a clear CTA or question; platform-native formatting. Vary formats.
6. **Measure**: define 2 metrics (e.g. profile visits and link clicks), review weekly, double down on top 20% posts.

## Output
`~/synus/outputs/<slug>/content-calendar.md` (+ `.csv` for import into a scheduler). Mark unverified claims. Offer to schedule via the user's tool if it has an API and credentials in the vault, after approval.
