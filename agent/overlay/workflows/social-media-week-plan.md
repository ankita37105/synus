# Workflow: social media week plan

**Purpose:** plan one week of social content (posts, captions, visuals, schedule) ready for the user to approve and publish.
**Skills:** social-content-calendar, competitor-research, image-processing-imagemagick, svg-logo-and-icon-creation, source-verification, docx-pdf-xlsx-generation (optional export), progress-reporting.
**Trigger:** on demand, or weekly via cron (e.g. `0 17 * * 5` to plan the next week). When scheduled, the output is always a draft for approval.

## Inputs
Brand and offer; audience; platforms (X, LinkedIn, Instagram, TikTok...); goal this week (launch, traffic, leads, awareness); tone and words to avoid; posts per platform; assets available (logo, photos, product links); events or news hooks. Defaults: 5 posts per platform, one theme for the week.

## Steps
1. **Context**: read last week's `~/synus/projects/<slug>-social/performance.md` if it exists (what worked). Optionally scan 3-5 competitor or peer accounts publicly with `competitor-research` for formats and topics, without copying text.
2. **Plan**: build `week-YYYY-MM-DD/calendar.md` with `social-content-calendar`: day, time in the user's time zone, platform, format, hook, call to action, link, asset needed.
3. **Write**: captions per platform in its native style and length limit, with 2 variants for the key post. Facts, prices and statistics must be verified (`source-verification`). No fake testimonials, fake urgency or fabricated stats.
4. **Visuals**: generate simple graphics (SVG to PNG, resized per platform) with `svg-logo-and-icon-creation` and `image-processing-imagemagick`; list photos the user must supply.
5. **Package**: `calendar.md` plus `posts/` (one file per post) and a CSV for scheduler import. Put in `~/synus/outputs/<slug>/`.
6. **Review pass**: check brand tone, claims, tags and handles, links, hashtags (3-5 relevant), and that no secrets or private data are in anything.

## Checkpoints (stop and ask)
- Before posting, scheduling, or replying on any account. This workflow drafts only; posting needs explicit approval per batch and a vault login label.
- Before mentioning real people, brands or customers by name.
- Before paid promotion or boosting.
- Before using photos or music the user did not supply.

## Definition of done
Complete calendar with every slot filled, caption and asset for each, claims verified, files in outputs, and the approval question asked.

## Report
Theme and goal; table of posts (day, platform, hook); what the user must supply or approve; one suggestion to measure next week.
