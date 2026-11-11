#!/usr/bin/env python3
"""Evidence-gathering first pass for rubric-based resume screening (stdlib only).

Usage:
  screen_resumes.py --rubric rubric.csv --out WORKDIR [--text-dir DIR] [--redact-names] FILES...

rubric.csv columns: criterion,weight,must_have,patterns,anchors
  patterns: case-insensitive regex (alternatives with |) used to locate evidence.
Supports .txt/.md, .docx (zipfile) and .pdf (via `pdftotext -layout` if installed).
Outputs evidence.csv, scores_draft.csv and parse_failures.csv (all mode 600). Scores are PROVISIONAL keyword evidence:
a human must read the resume and adjust them against the rubric anchors.
"""
import argparse
import csv
import os
import re
import shutil
import subprocess
import sys
import zipfile
from xml.etree import ElementTree

EMAIL = re.compile(r"[\w.+-]+@[\w-]+\.[\w.-]+")
PHONE = re.compile(r"\+?\d[\d\s().-]{7,}\d")
URL = re.compile(r"https?://\S+|www\.\S+|linkedin\.com/\S+")


def read_docx(path):
    with zipfile.ZipFile(path) as z:
        xml = z.read("word/document.xml")
    ns = "{http://schemas.openxmlformats.org/wordprocessingml/2006/main}"
    root = ElementTree.fromstring(xml)
    paras = []
    for p in root.iter(ns + "p"):
        paras.append("".join(t.text or "" for t in p.iter(ns + "t")))
    return "\n".join(paras)


def read_pdf(path):
    if not shutil.which("pdftotext"):
        raise RuntimeError("pdftotext not installed (apt package poppler-utils)")
    out = subprocess.run(["pdftotext", "-layout", path, "-"], capture_output=True, timeout=60)
    if out.returncode != 0:
        raise RuntimeError(out.stderr.decode(errors="replace").strip()[:200])
    return out.stdout.decode("utf-8", errors="replace")


def read_any(path):
    ext = os.path.splitext(path)[1].lower()
    if ext == ".docx":
        return read_docx(path)
    if ext == ".pdf":
        return read_pdf(path)
    if ext in (".txt", ".md", ".text", ""):
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read()
    raise RuntimeError(f"unsupported file type {ext} (convert to PDF/DOCX/TXT)")


def cell(s):
    """Neutralize spreadsheet formula injection from untrusted resume text."""
    s = str(s)
    return "'" + s if s[:1] in ("=", "+", "-", "@", chr(9), chr(13)) else s


def private_open(path):
    """Open for writing with mode 600 from creation (personal data)."""
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    os.chmod(path, 0o600)
    return os.fdopen(fd, "w", newline="", encoding="utf-8")


def redact(s):
    return URL.sub("[url]", PHONE.sub("[phone]", EMAIL.sub("[email]", s)))


def load_rubric(path):
    rows = []
    with open(path, newline="", encoding="utf-8") as f:
        for r in csv.DictReader(f):
            if not (r.get("criterion") or "").strip():
                continue
            rows.append({
                "criterion": r["criterion"].strip(),
                "weight": float(r.get("weight") or 1),
                "must_have": (r.get("must_have") or "").strip().lower() in ("y", "yes", "true", "1"),
                "regex": re.compile(r.get("patterns") or re.escape(r["criterion"]), re.I),
            })
    if not rows:
        sys.exit("rubric is empty")
    return rows


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--rubric", required=True)
    ap.add_argument("--out", required=True, help="work dir for evidence.csv and scores_draft.csv")
    ap.add_argument("--text-dir", help="where to save extracted text (default: <out>/../text)")
    ap.add_argument("--redact-names", action="store_true", help="replace first non-empty line with candidate ID in text copies")
    ap.add_argument("files", nargs="+")
    a = ap.parse_args()

    rubric = load_rubric(a.rubric)
    os.makedirs(a.out, exist_ok=True)
    text_dir = a.text_dir or os.path.join(os.path.dirname(os.path.abspath(a.out)), "text")
    os.makedirs(text_dir, exist_ok=True)
    total_w = sum(c["weight"] for c in rubric) or 1

    ev_rows, score_rows, failures = [], [], []
    for i, path in enumerate(sorted(a.files), 1):
        cid = f"C{i:03d}"
        try:
            text = read_any(path)
        except Exception as e:  # report, never drop silently
            failures.append((cid, os.path.basename(path), str(e)))
            continue
        if len(text.strip()) < 200:
            failures.append((cid, os.path.basename(path), "very little text (scanned PDF? needs OCR)"))
        lines = text.splitlines()
        if a.redact_names:
            for j, line in enumerate(lines):
                if line.strip():
                    lines[j] = f"[{cid}]"
                    break
        text = "\n".join(lines)  # name-redacted text is used for matching and snippets
        safe_text = redact(text)
        tpath = os.path.join(text_dir, f"{cid}.txt")
        with private_open(tpath) as f:
            f.write(safe_text)

        row = {"candidate_id": cid, "file": cell(os.path.basename(path))}
        weighted, gaps = 0.0, []
        for c in rubric:
            matches = list(c["regex"].finditer(text))
            terms = sorted({m.group(0).lower() for m in matches})
            n = len(matches)
            prov = 0 if n == 0 else (1 if n < 3 else 3)
            row[c["criterion"] + " (hits)"] = n
            row[c["criterion"] + " (prov 0-5)"] = prov
            weighted += c["weight"] * prov / 5
            if c["must_have"] and n == 0:
                gaps.append(c["criterion"])
            for m in matches[:3]:
                s = max(0, m.start() - 80)
                snippet = " ".join(redact(text[s:m.end() + 80]).split())
                ev_rows.append({"candidate_id": cid, "criterion": c["criterion"],
                                "terms": cell("; ".join(terms)), "snippet": cell(snippet)})
        row["must_have_gaps"] = "; ".join(gaps)
        row["weighted_score_0_100"] = round(100 * weighted / total_w, 1)
        row["human_score_0_100"] = ""
        row["decision"] = ""
        row["reviewer_notes"] = ""
        score_rows.append(row)

    with private_open(os.path.join(a.out, "evidence.csv")) as f:
        w = csv.DictWriter(f, fieldnames=["candidate_id", "criterion", "terms", "snippet"])
        w.writeheader()
        w.writerows(ev_rows)
    score_rows.sort(key=lambda r: (r["must_have_gaps"] != "", -r["weighted_score_0_100"]))
    if score_rows:
        with private_open(os.path.join(a.out, "scores_draft.csv")) as f:
            w = csv.DictWriter(f, fieldnames=list(score_rows[0].keys()))
            w.writeheader()
            w.writerows(score_rows)
    with private_open(os.path.join(a.out, "parse_failures.csv")) as f:
        w = csv.writer(f)
        w.writerow(["candidate_id", "file", "problem"])
        w.writerows((cid, cell(fn), cell(err)) for cid, fn, err in failures)

    print(f"scored {len(score_rows)} of {len(a.files)} file(s); rubric {len(rubric)} criteria")
    for r in score_rows[:10]:
        print(f"  {r['candidate_id']} {r['weighted_score_0_100']:5.1f}  gaps: {r['must_have_gaps'] or '-'}  ({r['file']})")
    for cid, fn, err in failures:
        print(f"  WARN {cid} {fn}: {err}")
    print("PROVISIONAL keyword evidence only - a human must review and decide.")


if __name__ == "__main__":
    main()
