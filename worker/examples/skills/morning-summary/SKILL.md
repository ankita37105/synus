---
name: morning-summary
description: Build a short morning briefing from a list of news or status pages, with headlines, one-line takeaways and links.
tools: browser_scrape, browser_navigate, exec_python
---
# morning-summary

Produce a briefing that can be read in under two minutes.

## Inputs (from the task prompt)

- `sources`: list of `{name, url, selector}` where `selector` matches headline links (for example `h2 a`).
- `max_per_source` (default 5).
- `topics` (optional): keywords to prioritise.

## Steps

1. For each source, call `browser_scrape` with `extract` = `links`, `selector` set to the source selector, and `limit` = `max_per_source` times 3 so there is room to filter.
2. Drop entries with empty text, duplicate `href` values, and navigation links (text under 15 characters).
3. Use `exec_python` to deduplicate near-identical headlines across sources: lowercase, strip punctuation, and treat two headlines as duplicates when their word sets overlap by 70% or more. Print the survivors as JSON, ranked with `topics` matches first.
4. For the top three items overall, call `browser_scrape` on the article URL with `selector` = `p`, `limit` = 4, and write a one-sentence takeaway from the text returned. If the page fails, keep the headline and omit the takeaway.
5. Output sections:
   - `## Top stories`: three items, each `**Headline** (source): takeaway. [link]`.
   - `## More`: remaining headlines as bullets with links, grouped by source, at most `max_per_source` each.
   - `## Gaps`: sources that failed and the error text.

## Rules

- Quote at most a short phrase from any article; summarise in your own words.
- No opinions or predictions. State only what the pages say.
- If every source failed, say so plainly and stop.
