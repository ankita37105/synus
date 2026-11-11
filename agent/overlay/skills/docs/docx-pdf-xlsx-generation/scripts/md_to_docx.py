#!/usr/bin/env python3
"""Convert simple Markdown to .docx.

Usage: md_to_docx.py input.md output.docx
Supports: # headings, paragraphs, - / * / 1. lists, **bold**, *italic*, `code`,
pipe tables, and ![alt](path) images (local files).
Deps: pip install python-docx
"""
import re
import sys

from docx import Document
from docx.shared import Inches

INLINE = re.compile(r"(\*\*[^*]+\*\*|\*[^*]+\*|`[^`]+`)")


def add_runs(par, text):
    for part in INLINE.split(text):
        if not part:
            continue
        if part.startswith("**") and part.endswith("**"):
            par.add_run(part[2:-2]).bold = True
        elif part.startswith("`") and part.endswith("`"):
            par.add_run(part[1:-1]).font.name = "Courier New"
        elif part.startswith("*") and part.endswith("*") and len(part) > 2:
            par.add_run(part[1:-1]).italic = True
        else:
            par.add_run(part)


def convert(src, dst):
    doc = Document()
    lines = open(src, encoding="utf-8").read().splitlines()
    i = 0
    while i < len(lines):
        line = lines[i].rstrip()
        if not line.strip():
            i += 1
            continue
        m = re.match(r"^(#{1,6})\s+(.*)", line)
        if m:
            doc.add_heading(m.group(2), min(len(m.group(1)), 4) if len(m.group(1)) > 1 else 0 if i == 0 else 1)
        elif re.match(r"^!\[.*\]\((.+)\)", line):
            path = re.match(r"^!\[.*\]\((.+)\)", line).group(1)
            try:
                doc.add_picture(path, width=Inches(6))
            except Exception as exc:  # missing image should not abort the document
                doc.add_paragraph(f"[image missing: {path} ({exc})]")
        elif line.lstrip().startswith("|"):
            rows = []
            while i < len(lines) and lines[i].lstrip().startswith("|"):
                cells = [c.strip() for c in lines[i].strip().strip("|").split("|")]
                if not all(re.fullmatch(r":?-{2,}:?", c) for c in cells):
                    rows.append(cells)
                i += 1
            table = doc.add_table(rows=len(rows), cols=max(len(r) for r in rows))
            table.style = "Light Grid Accent 1"
            for r, cells in enumerate(rows):
                for c, text in enumerate(cells):
                    table.cell(r, c).text = text
            continue
        elif re.match(r"^\s*[-*]\s+", line):
            add_runs(doc.add_paragraph(style="List Bullet"), re.sub(r"^\s*[-*]\s+", "", line))
        elif re.match(r"^\s*\d+\.\s+", line):
            add_runs(doc.add_paragraph(style="List Number"), re.sub(r"^\s*\d+\.\s+", "", line))
        else:
            para = [line]
            while i + 1 < len(lines) and lines[i + 1].strip() and not re.match(r"^(#|\s*[-*]\s|\s*\d+\.\s|\||!\[)", lines[i + 1]):
                i += 1
                para.append(lines[i].strip())
            add_runs(doc.add_paragraph(), " ".join(para))
        i += 1
    doc.save(dst)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    convert(sys.argv[1], sys.argv[2])
    print("wrote", sys.argv[2])
