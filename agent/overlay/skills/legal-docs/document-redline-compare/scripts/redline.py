#!/usr/bin/env python3
"""Redline two document versions (.docx, .pdf, .md, .txt) into HTML + a markdown summary.

Usage: redline.py ORIGINAL REVISED [-o redline.html] [--summary changes.md]
Stdlib only. PDF input needs `pdftotext` (poppler-utils).
Exit 0 = identical text, 1 = differences found, 2 = error.
"""
import argparse
import difflib
import html
import re
import shutil
import subprocess
import sys
import zipfile
import xml.etree.ElementTree as ET

W = "{http://schemas.openxmlformats.org/wordprocessingml/2006/main}"


def read_docx(path):
    with zipfile.ZipFile(path) as z:
        root = ET.fromstring(z.read("word/document.xml"))
    paras = []
    for p in root.iter(W + "p"):
        parts = []
        for node in p.iter():
            if node.tag == W + "t" and node.text:
                parts.append(node.text)
            elif node.tag == W + "tab":
                parts.append("\t")
            elif node.tag in (W + "br", W + "cr"):
                parts.append(" ")
            elif node.tag == W + "delText":
                pass  # text already deleted by tracked changes: skip
        paras.append("".join(parts))
    return paras


def read_pdf(path):
    if not shutil.which("pdftotext"):
        raise RuntimeError("pdftotext not found (install poppler-utils)")
    out = subprocess.run(["pdftotext", "-layout", path, "-"], capture_output=True,
                         text=True, check=True).stdout
    # pdftotext rarely emits blank lines between paragraphs, so rebuild them:
    # a new paragraph starts at a blank line, a page break, a numbered/lettered
    # clause or an ALL-CAPS heading, or after a line ending a sentence/heading.
    starts = re.compile(r"^(\d+[.)]\s|\d+(\.\d+)+\.?\s|\([a-zA-Z0-9]{1,4}\)\s|[a-z]\)\s|[ivx]{1,4}[.)]\s"
                        r"|(ARTICLE|SECTION|SCHEDULE|EXHIBIT|ANNEX)\b|[A-Z][A-Z0-9 ,&'-]{3,}$)")
    paras, cur = [], []
    for raw in out.replace("\f", "\n\n").splitlines():
        line = raw.strip()
        if not line or (cur and starts.match(line)):
            if cur:
                paras.append(cur)
            cur = [line] if line else []
            continue
        if cur and cur[-1].endswith("-") and line[:1].isalpha():
            cur[-1] = cur[-1][:-1] + line  # re-join hyphenated word
        else:
            cur.append(line)
        if re.search(r"[.:;]$", line) and len(line) < 60:
            paras.append(cur)
            cur = []
    if cur:
        paras.append(cur)
    return [" ".join(p) for p in paras]


def read_text(path):
    with open(path, encoding="utf-8", errors="replace") as f:
        return re.split(r"\n\s*\n", f.read())


def load(path):
    low = path.lower()
    if low.endswith(".docx"):
        paras = read_docx(path)
    elif low.endswith(".pdf"):
        paras = read_pdf(path)
    else:
        paras = read_text(path)
    return [re.sub(r"\s+", " ", p).strip() for p in paras if p.strip()]


def _wrap(text, mark):
    """Wrap the non-space core of text in a markdown mark, keeping outer spaces."""
    core = text.strip()
    if not core:
        return text
    lead = text[:len(text) - len(text.lstrip())]
    trail = text[len(text.rstrip()):]
    return f"{lead}{mark}{core}{mark}{trail}"


def word_diff(a, b):
    ta, tb = re.findall(r"\S+|\s+", a), re.findall(r"\S+|\s+", b)
    out_html, out_md = [], []
    for op, i1, i2, j1, j2 in difflib.SequenceMatcher(None, ta, tb, autojunk=False).get_opcodes():
        old, new = "".join(ta[i1:i2]), "".join(tb[j1:j2])
        if op == "equal":
            out_html.append(html.escape(old))
            out_md.append(old)
            continue
        if old:
            out_html.append(f"<del>{html.escape(old)}</del>")
            out_md.append(_wrap(old, "~~"))
        if new:
            out_html.append(f"<ins>{html.escape(new)}</ins>")
            out_md.append(_wrap(new, "**"))
    return "".join(out_html), "".join(out_md).strip()


def main():
    ap = argparse.ArgumentParser(description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("original")
    ap.add_argument("revised")
    ap.add_argument("-o", "--out", default="redline.html")
    ap.add_argument("--summary", help="write a markdown list of changes here")
    a = ap.parse_args()
    try:
        A, B = load(a.original), load(a.revised)
    except (OSError, RuntimeError, zipfile.BadZipFile, ET.ParseError,
            subprocess.CalledProcessError, KeyError) as e:
        print(f"error: {e}", file=sys.stderr)
        return 2
    if not A or not B:
        print("error: no text extracted from one input (scanned PDF? run OCR first)", file=sys.stderr)
        return 2

    body, changes = [], []
    counts = {"changed": 0, "inserted": 0, "deleted": 0}
    sm = difflib.SequenceMatcher(None, A, B, autojunk=False)
    for op, i1, i2, j1, j2 in sm.get_opcodes():
        if op == "equal":
            body += [f"<p>{html.escape(p)}</p>" for p in A[i1:i2]]
            continue
        old, new = A[i1:i2], B[j1:j2]
        if op == "replace":
            # pair similar paragraphs; leftovers become pure insert/delete
            n = min(len(old), len(new))
            for k in range(n):
                h, m = word_diff(old[k], new[k])
                body.append(f'<p class="chg">{h}</p>')
                changes.append(f"- CHANGED (orig para {i1 + k + 1}): {m}")
                counts["changed"] += 1
            old, new = old[n:], new[n:]
            i1 += n
            j1 += n
        for k, p in enumerate(old):
            body.append(f'<p class="chg"><del>{html.escape(p)}</del></p>')
            changes.append(f"- DELETED (orig para {i1 + k + 1}): ~~{p}~~")
            counts["deleted"] += 1
        for k, p in enumerate(new):
            body.append(f'<p class="chg"><ins>{html.escape(p)}</ins></p>')
            changes.append(f"- INSERTED (new para {j1 + k + 1}): **{p}**")
            counts["inserted"] += 1

    total = sum(counts.values())
    head = (f"{html.escape(a.original)} -> {html.escape(a.revised)}: "
            f"{counts['changed']} changed, {counts['inserted']} inserted, {counts['deleted']} deleted paragraphs")
    page = f"""<!doctype html><html><head><meta charset="utf-8"><title>Redline</title>
<style>body{{font:15px/1.5 Georgia,serif;max-width:52em;margin:2em auto;padding:0 1em}}
del{{color:#b00020;text-decoration:line-through;background:#fde8ea}}
ins{{color:#05620f;text-decoration:underline;background:#e6f6e8}}
p.chg{{border-left:3px solid #e0a800;padding-left:.6em}}.meta{{font:13px sans-serif;color:#555}}</style>
</head><body><p class="meta">{head}<br>Mechanical text comparison; formatting, tables and images are not compared. Not legal advice.</p>
{chr(10).join(body)}</body></html>"""
    with open(a.out, "w", encoding="utf-8") as f:
        f.write(page)
    if a.summary:
        with open(a.summary, "w", encoding="utf-8") as f:
            f.write(f"# Changes\n\n{head}\n\n" + ("\n".join(changes) or "No text changes.") + "\n")
    print(head)
    return 1 if total else 0


if __name__ == "__main__":
    sys.exit(main())
