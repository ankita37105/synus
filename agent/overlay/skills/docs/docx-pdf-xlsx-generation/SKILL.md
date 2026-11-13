---
name: docx-pdf-xlsx-generation
description: "Generate Word (.docx), PDF and Excel (.xlsx) documents from content using python-docx, reportlab/weasyprint and openpyxl; verify the output."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [docx, pdf, xlsx, word, excel, spreadsheet, document, report, export, office, python-docx, openpyxl, reportlab]
    related_skills: [web-research-report, data-analysis-python, charts-and-visualization]
---

# DOCX, PDF and XLSX generation

## In Synus cloud (no shell)
No Python, pip, pandoc, LibreOffice or scripts: skip the install, `md_to_docx.py`, weasyprint/reportlab/openpyxl code and the `soffice`/`pdftoppm` checks. Use `create_file`:
- **Word**: `kind=docx`, content = Markdown. One `#` title, `##`/`###` sections (become real heading styles), short paragraphs, `-`/`1.` lists, `**bold**`, pipe tables (header row + `---` separator, keep to ~6 columns). No raw HTML, no images (put chart data in a table instead).
- **PDF**: `kind=pdf`, same Markdown. Title, a one-line subtitle (date/author), then sections; split very wide tables in two.
- **Excel/CSV**: `kind=xlsx` or `kind=csv`, content = a Markdown table or CSV text, header row first, one row per record, plain numbers (no currency symbols or thousands separators inside numeric cells; put units in the header, e.g. `Price (USD)`), ISO dates. Formulas and styling are not available: compute totals yourself and add a clearly labelled total row.
- Several files: one `create_file` call per file, descriptive names (`q3-sales-report.docx`).
Verify by re-reading your content before the call: no placeholders, numbers match the source, the same column count on every table row. Then tell the user the file name and what is in it.

```bash
uv pip install python-docx openpyxl reportlab weasyprint markdown pypdf
```
Write the content in Markdown first (`report.md`), then convert. Save to `~/synus/outputs/<slug>/`.

## Word (.docx)
Quick path: `scripts/md_to_docx.py report.md report.docx` (headings, paragraphs, bullets, bold/italic, tables, images). Manual:
```python
from docx import Document
from docx.shared import Pt, Inches
d = Document(); d.add_heading("Title", 0); d.add_paragraph("Body text.")
t = d.add_table(rows=1, cols=3); t.style = "Light Grid Accent 1"
d.add_picture("chart.png", width=Inches(6)); d.save("out.docx")
```
Use real heading styles (navigation pane/TOC), set margins and base font (`d.styles["Normal"].font.size = Pt(11)`), page numbers via field codes only if needed.

## PDF
- From HTML/Markdown (best typography): `weasyprint report.html report.pdf` (`markdown.markdown(text, extensions=["tables","fenced_code"])` then wrap in HTML with CSS `@page { size: A4; margin: 2cm }`).
- Programmatic: reportlab `SimpleDocTemplate` + `Paragraph`, `Table`, `Image`.
- Headless browser alternative: Playwright `page.pdf(format="A4", print_background=True)`.
- Manipulate: `pypdf` for merge/split/extract text (`PdfReader(f).pages[0].extract_text()`).

## Excel (.xlsx)
```python
from openpyxl import Workbook
from openpyxl.styles import Font, PatternFill
from openpyxl.utils import get_column_letter
wb = Workbook(); ws = wb.active; ws.title = "Data"
ws.append(["Item", "Qty", "Price", "Total"])
for r in range(2, 12): ws.append([f"Item {r}", r, 9.5, f"=B{r}*C{r}"])      # live formulas, not pasted values
for c in ws[1]: c.font = Font(bold=True, color="FFFFFF"); c.fill = PatternFill("solid", fgColor="2563EB")
ws.freeze_panes = "A2"; ws.auto_filter.ref = ws.dimensions
for i in range(1, 5): ws.column_dimensions[get_column_letter(i)].width = 16
wb.save("out.xlsx")
```
pandas: `df.to_excel("out.xlsx", index=False)` then style with openpyxl. Native charts: `openpyxl.chart.BarChart`.

## Verify (mandatory)
- Reopen the file with the library and assert key content (headings, row counts, formulas).
- Convert to PDF/images to inspect layout if LibreOffice exists: `soffice --headless --convert-to pdf out.docx` then look at pages (`pdftoppm -png -r 60`).
- Check: no placeholder text left, tables fit the page, numbers match the source data, fonts embedded (PDF), file opens (size > 0).
- Do not embed secrets or hidden metadata; set `core_properties.author` to the user's name or leave blank.

Report the output paths and page/sheet counts.
