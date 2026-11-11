#!/usr/bin/env python3
"""QA a translation against its source: keys, placeholders, HTML tags, empties, glossary.

Usage:
  l10n_check.py SOURCE TARGET [--glossary glossary.csv]

SOURCE and TARGET are both JSON (nested objects/arrays ok) or both gettext
(.po/.pot). For PO files the msgid is the source text. Exit code 1 on errors.
Stdlib only.
"""
import argparse
import ast
import csv
import json
import re
import sys

PLACEHOLDER = re.compile(
    r"\{\{\s*[\w.-]+\s*\}\}"                      # {{name}}
    r"|\$\{[\w.-]+\}"                             # ${name}
    r"|\{[\w.-]*\}"                               # {name} {0} {}
    r"|%(?:\d+\$)?[-+ #0]*\d*(?:\.\d+)?[sdifuxXeEgGc@]"  # printf
    r"|%\([\w]+\)[sd]"                            # python %(name)s
)
TAG = re.compile(r"</?([a-zA-Z][\w-]*)[^>]*>")


def flatten(obj, prefix=""):
    out = {}
    if isinstance(obj, dict):
        for k, v in obj.items():
            out.update(flatten(v, f"{prefix}.{k}" if prefix else str(k)))
    elif isinstance(obj, list):
        for i, v in enumerate(obj):
            out.update(flatten(v, f"{prefix}[{i}]"))
    else:
        out[prefix] = "" if obj is None else str(obj)
    return out


def po_unquote(s):
    try:
        return ast.literal_eval('"' + s + '"')
    except (ValueError, SyntaxError):
        return s


def load_po(path):
    """Return (sources, targets): {key: source_text}, {key: [msgstr forms]}."""
    srcs, tgts = {}, {}
    entries, cur, field = [], {}, None
    with open(path, encoding="utf-8") as f:
        for raw in f:
            line = raw.strip()
            if not line:
                if cur:
                    entries.append(cur)
                cur, field = {}, None
                continue
            if line.startswith("#"):
                continue
            m = re.match(r'^(msgctxt|msgid_plural|msgid|msgstr(?:\[\d+\])?)\s+"(.*)"$', line)
            if m:
                if m.group(1) in ("msgctxt", "msgid") and "msgstr" in "".join(cur):
                    entries.append(cur)
                    cur = {}
                field = m.group(1)
                cur[field] = po_unquote(m.group(2))
            elif line.startswith('"') and field:
                cur[field] += po_unquote(line[1:-1])
    if cur:
        entries.append(cur)
    for e in entries:
        mid = e.get("msgid", "")
        if not mid:
            continue  # header
        key = (e["msgctxt"] + " | " if "msgctxt" in e else "") + mid
        srcs[key] = mid + ("\n" + e["msgid_plural"] if "msgid_plural" in e else "")
        tgts[key] = [e[k] for k in sorted(e) if k.startswith("msgstr")]
    return srcs, tgts


def load(path):
    if path.endswith((".po", ".pot")):
        return load_po(path)
    with open(path, encoding="utf-8-sig") as f:
        flat = flatten(json.load(f))
    return flat, {k: [v] for k, v in flat.items()}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("source")
    ap.add_argument("target")
    ap.add_argument("--glossary", help="CSV with header source,target[,note]")
    a = ap.parse_args()
    is_po = a.source.endswith((".po", ".pot"))
    src, _ = load(a.source)
    _, tgt = load(a.target)
    errors, warns = [], []

    for k in src:
        if k not in tgt:
            errors.append(f"missing: {k!r}")
    for k in tgt:
        if k not in src:
            (warns if is_po else errors).append(f"extra: {k!r}")

    for k, stext in src.items():
        forms = tgt.get(k)
        if forms is None:
            continue
        if not any(f.strip() for f in forms):
            errors.append(f"empty: {k!r}")
            continue
        src_ph = PLACEHOLDER.findall(stext)
        for form in forms:
            if not form.strip():
                errors.append(f"empty plural form: {k!r}")
                continue
            # every placeholder in the translation must exist in the source,
            # and (for single-form entries) the multiset must match exactly
            if not set(PLACEHOLDER.findall(form)) <= set(src_ph) or (
                len(forms) == 1 and sorted(PLACEHOLDER.findall(form)) != sorted(src_ph)
            ):
                errors.append(f"placeholders: {k!r} src={src_ph} tgt={PLACEHOLDER.findall(form)}")
                break
        first = forms[0]
        if sorted(TAG.findall(stext.split("\n")[0])) != sorted(TAG.findall(first)):
            errors.append(f"html tags: {k!r}")
        if first == stext and len(re.findall(r"[^\W\d_]{3,}", stext)) > 1:
            warns.append(f"same as source (untranslated?): {k!r}")

    if a.glossary:
        with open(a.glossary, encoding="utf-8-sig", newline="") as f:
            for row in csv.DictReader(f):
                gs, gt = (row.get("source") or "").strip(), (row.get("target") or "").strip()
                if not gs or not gt:
                    continue
                pat = re.compile(rf"(?<!\w){re.escape(gs)}(?!\w)", re.I)
                for k, stext in src.items():
                    if k in tgt and pat.search(stext) and not any(gt.lower() in f.lower() for f in tgt[k]):
                        warns.append(f"glossary {gs!r} -> {gt!r} not used: {k!r}")

    for e in errors:
        print("ERROR", e)
    for w in warns:
        print("WARN ", w)
    print(f"checked {len(src)} entries: {len(errors)} errors, {len(warns)} warnings")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
