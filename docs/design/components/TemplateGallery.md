# TemplateGallery

File: `web-panel/src/lib/components/templates/TemplateGallery.svelte` · kit: `/dev/kit#Templates`

## Problem
Browse and find starter bots by category or by word.

## Existing patterns
`Segmented` pills, connectors catalog search (`filterCatalog`), `EmptyState`.

## Props
`templates: BotTemplate[]`, `addedIds?: string[]`, `addingIds?: string[]`, `categories?` (default All, General, Sales,
Marketing, Support, Engineering, Ops, Personal), `category` (bindable, `'All'`), `query` (bindable), `variant`
(`'grid' | 'list'`), `onadd(t)`, `onopen(t)`. Filtering is `filterTemplates()` in `templates.ts` (unit-tested).

## Variants
Grid (1 / 2 / 3 columns at base / sm / lg) · list.

## States
Results · no match (with "Clear filters") · no templates at all.

## Tokens
Inherits TemplateCard; the search box uses the Input outline tokens, pill-shaped.

## Accessibility
Categories are a `role=group` of `aria-pressed` buttons; search has a hidden label; the result count is announced in
a polite live region; results are a list labelled "Templates".
Test ids: `template-gallery`, `template-search`, `template-empty`.

## Open questions
- Category matching is exact (case-insensitive): "Ops" is not "Operations". Settle the list with the catalogue.
- Featured / "From the team" rows are not built.
