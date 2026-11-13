---
name: charts-and-visualization
description: "Turn data into clear, accurate charts, graphs and small dashboards: pick the right chart type, design it well, and deliver it as a self-contained HTML page with inline SVG (or a single SVG), with matplotlib on servers."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos, windows]
metadata:
  hermes:
    tags: [chart, graph, plot, visualization, dashboard, data-visualization, svg, bar-chart, line-chart, kpi]
    related_skills: [csv-data-analysis, single-file-web-page, financial-model-spreadsheet, docx-pdf-xlsx-generation]
---

# Charts and visualization

Use when the user wants a chart, graph, plot, dashboard or "visualize this", or when an analysis (see `csv-data-analysis`) has numbers that read better as a picture. Data can come from an upload, a pasted table, web research or your own calculation.

The bar: a reader gets the point in 5 seconds, and every mark is accurate to the data.

## 1. Message first
Write the one-sentence takeaway before drawing ("Q3 revenue fell only in North"). That sentence becomes the chart title. Neutral titles ("Revenue by region") go in the subtitle, with units and period ("USD, Jul-Sep 2026").

## 2. Pick the chart
| Question | Chart |
|---|---|
| Compare categories | Horizontal bar, sorted descending (long labels fit) |
| Change over time | Line (many points) or column (few periods, <= 12) |
| Part of a whole | Stacked bar or 100% bar; pie/donut only for 2-4 slices |
| Distribution | Histogram or box/strip plot |
| Relationship of two numbers | Scatter (optional trend line) |
| Many series over time | Small multiples (one mini chart per series) instead of spaghetti lines |
| Target vs actual | Bar with a target marker, or bullet chart |
| Headline numbers | KPI tiles: big number, label, change vs previous period |

Avoid: 3D, dual y-axes (use two charts), pies with more than 4 slices, rainbow palettes, truncated bar axes.

## 3. Design rules
- **Accuracy**: bar/column axes start at 0. Line charts may zoom the y-axis but label it. Equal spacing for equal time steps; show gaps for missing periods.
- **Less ink**: light horizontal gridlines only (or none with direct labels), no borders, no background fills, no shadows.
- **Labels**: direct-label lines at their end and bars at their tip instead of legends where possible. Round labels (12.4k, 38%). Units in subtitle or axis title. Readable type: 12-14 px labels, 18-22 px title.
- **Color**: one neutral grey for context plus one brand/highlight color for the point of the chart. For categories use a qualitative set of <= 6 distinct, color-blind safe colors, e.g. `#2563eb #f59e0b #10b981 #ef4444 #8b5cf6 #64748b`. Sequential data: one hue, light to dark. Diverging (above/below a target): two hues around a neutral midpoint. Never rely on color alone (add labels or patterns). Contrast >= 4.5:1 for text.
- **Order**: sort categories by value unless they have a natural order (months, age bands, ratings).
- **Annotate** the one thing that matters (a dip, a launch date, a target line) with a short note.
- **Source line** under every chart: "Source: sales_export.csv, 1,284 rows, Jul-Sep 2026".

## 4. Dashboards
Top row 3-5 KPI tiles; below, 2-4 charts in a responsive grid, most important top-left; one shared color meaning across all charts; a short "What this shows" paragraph and notes on data quality at the bottom. No more than ~6 visuals per page.

## In Synus cloud (no shell)
There is no matplotlib, Python or chart library, and you cannot see a rendered screenshot. Skip any install/script/`savefig` steps. Build the chart by hand as SVG with computed coordinates:
1. Get the numbers (`read_file` the upload, or use your analysis). Aggregate first; chart at most ~50 bars/points per chart (bucket or top-N + "Other" beyond that).
2. Compute the geometry explicitly in your reasoning before writing markup:
   - Plot area: e.g. `viewBox="0 0 720 400"`, margins left 56 (or ~150 for horizontal bar labels), right 24, top 56, bottom 48.
   - Nice axis max: round the data max up to 1, 2, 2.5 or 5 x 10^n; 4-5 ticks.
   - Scale: `y = top + plotH * (1 - value/axisMax)`; bar height `plotH * value/axisMax`; x for point i of n: `left + i * plotW/(n-1)` (line) or band width `plotW/n` with ~25% padding (bars).
   - Write a small table of value -> pixel for each mark and double-check the largest and smallest before writing the SVG.
3. Markup rules: `<svg viewBox=... role="img" aria-labelledby="t d">` with `<title id="t">` and `<desc id="d">` summarizing the data; `<rect>` for bars, `<polyline>`/`<path>` for lines, `<circle>` for points, `<text>` for labels (`text-anchor`, `font-family: system-ui, sans-serif`); `width="100%"` so it scales. Add a `<title>` inside each mark for hover tooltips (e.g. `<rect ...><title>North: 41,200</title></rect>`). No external fonts, images or scripts required.
4. Deliver:
   - One chart: `create_file kind=svg` with the complete `<svg xmlns="http://www.w3.org/2000/svg" ...>` document.
   - Several charts or a dashboard: `create_file kind=html` with ONE complete self-contained HTML document: `<!DOCTYPE html>`, inline `<style>` (CSS variables for colors, `prefers-color-scheme: dark` overrides, responsive CSS grid, `max-width` ~1100px), KPI tiles as HTML, each chart as inline `<svg>` inside a `<figure>` with `<figcaption>` source line, and an HTML `<table>` of the underlying numbers below (accessible fallback). No Chart.js, D3, Plotly or any CDN. Small vanilla `<script>` is fine only for optional niceties (e.g. a toggle); the charts must render without it.
   - The underlying numbers as `create_file kind=xlsx` (Markdown table or CSV text, header first) when the user may reuse them.
   - For a deck or document: put the numbers in a table in `kind=pptx`/`docx`/`pdf` Markdown and attach the SVG/HTML chart separately (these Markdown-based files do not embed your SVG).
5. Tell the user they can preview the HTML/SVG in the chat, state the takeaway, and offer tweaks (chart type, colors, period).

### Minimal bar chart pattern (adapt, don't paste)
```svg
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 720 300" width="100%" role="img" aria-labelledby="t d" font-family="system-ui, sans-serif">
  <title id="t">North is the only region that shrank in Q3</title>
  <desc id="d">Q3 revenue by region, USD: East 61,000; West 55,500; South 48,200; North 41,200.</desc>
  <text x="0" y="24" font-size="20" font-weight="600" fill="#0f172a">North is the only region that shrank in Q3</text>
  <text x="0" y="46" font-size="13" fill="#64748b">Revenue by region, USD, Jul-Sep 2026</text>
  <!-- plot: left 90, width 560, axisMax 70,000 -> 8 px per 1,000 -->
  <g font-size="13" fill="#334155">
    <text x="80" y="88" text-anchor="end">East</text><rect x="90" y="72" width="488" height="24" rx="3" fill="#94a3b8"><title>East: 61,000</title></rect><text x="584" y="88">61.0k</text>
    <text x="80" y="130" text-anchor="end">West</text><rect x="90" y="114" width="444" height="24" rx="3" fill="#94a3b8"><title>West: 55,500</title></rect><text x="540" y="130">55.5k</text>
    <text x="80" y="172" text-anchor="end">South</text><rect x="90" y="156" width="386" height="24" rx="3" fill="#94a3b8"><title>South: 48,200</title></rect><text x="482" y="172">48.2k</text>
    <text x="80" y="214" text-anchor="end">North</text><rect x="90" y="198" width="330" height="24" rx="3" fill="#2563eb"><title>North: 41,200 (-18% vs Q2)</title></rect><text x="426" y="214" fill="#2563eb" font-weight="600">41.2k (-18%)</text>
  </g>
  <text x="0" y="280" font-size="11" fill="#64748b">Source: sales_export.csv, 1,284 rows</text>
</svg>
```

## With a shell (server runs)
Python + matplotlib (or plotly for interactive HTML): `fig, ax = plt.subplots(figsize=(8, 4.5))`; remove top/right spines, light y-grid, `ax.bar_label` for direct labels, highlight color for the key bar; title = takeaway; `fig.savefig("chart.png", dpi=200, bbox_inches="tight")` and also `chart.svg`. For dashboards, either plotly `write_html(..., include_plotlyjs="inline")` for a self-contained file, or the inline-SVG HTML approach above. Same design rules.

## Checklist before sending
- Title states the takeaway; subtitle has units and period; source line present.
- Chart type matches the question; bars start at zero; sorted sensibly.
- Pixel math double-checked against the data (largest, smallest, one middle value).
- <= 6 colors, highlight used for the point, readable in dark mode, not color-only.
- Self-contained: no external scripts, fonts or images required to render.
