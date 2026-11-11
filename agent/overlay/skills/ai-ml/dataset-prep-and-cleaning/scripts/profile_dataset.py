#!/usr/bin/env python3
"""Quick stdlib-only profile of a CSV or JSONL dataset, written as Markdown.

Usage: python3 profile_dataset.py data.csv [--label COL] [--out profile.md] [--max-rows N]
Reports row count, per-column null %, unique count, top values, numeric min/max,
string length stats, exact duplicate rows and label distribution. Prints no raw
cell values longer than 40 chars (truncated) to limit leaking sensitive data.
"""
import argparse
import collections
import csv
import hashlib
import json
import statistics
import sys


def load_rows(path, max_rows):
    if path.endswith((".jsonl", ".ndjson")):
        with open(path, encoding="utf-8") as f:
            for i, line in enumerate(f):
                if max_rows and i >= max_rows:
                    break
                line = line.strip()
                if not line:
                    continue
                obj = json.loads(line)
                if not isinstance(obj, dict):
                    obj = {"value": obj}
                yield {k: v if isinstance(v, str) or v is None else json.dumps(v)
                       for k, v in obj.items()}
    else:
        try:
            csv.field_size_limit(sys.maxsize)
        except OverflowError:
            csv.field_size_limit(2**31 - 1)
        with open(path, encoding="utf-8-sig", newline="") as f:
            sample = f.read(8192)
            f.seek(0)
            try:
                dialect = csv.Sniffer().sniff(sample, delimiters=",;\t|")
            except csv.Error:
                dialect = csv.excel
            for i, row in enumerate(csv.DictReader(f, dialect=dialect, restkey="_extra_fields")):
                if max_rows and i >= max_rows:
                    break
                yield {k: json.dumps(v) if isinstance(v, list) else v for k, v in row.items()}


def as_float(v):
    try:
        return float(v)
    except (TypeError, ValueError):
        return None


def short(v):
    s = str(v)
    return s if len(s) <= 40 else s[:37] + "..."


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("path")
    ap.add_argument("--label")
    ap.add_argument("--out")
    ap.add_argument("--max-rows", type=int, default=0)
    a = ap.parse_args()

    cols = collections.OrderedDict()
    hashes = collections.Counter()
    n = 0
    for row in load_rows(a.path, a.max_rows):
        n += 1
        hashes[hashlib.sha256(json.dumps(row, sort_keys=True).encode()).hexdigest()] += 1
        for k in row:
            # a column first seen now was missing (null) in all earlier rows
            cols.setdefault(k, {"null": n - 1, "vals": collections.Counter(), "nums": [], "lens": []})
        for k, c in cols.items():
            v = row.get(k)
            if v is None or str(v).strip() == "":
                c["null"] += 1
                continue
            c["vals"][v] += 1
            c["lens"].append(len(str(v)))
            f = as_float(v)
            if f is not None:
                c["nums"].append(f)

    dups = sum(cnt - 1 for cnt in hashes.values() if cnt > 1)
    out = [f"# Profile: {a.path}", "", f"- Rows: {n}", f"- Columns: {len(cols)}",
           f"- Exact duplicate rows: {dups}", "",
           "| column | null % | unique | numeric | min | max | len p50 | len max | top values |",
           "|---|---|---|---|---|---|---|---|---|"]
    for k, c in cols.items():
        nonnull = n - c["null"]
        numeric = nonnull > 0 and len(c["nums"]) == nonnull
        mn = min(c["nums"]) if numeric else ""
        mx = max(c["nums"]) if numeric else ""
        lp50 = statistics.median(c["lens"]) if c["lens"] else ""
        lmax = max(c["lens"]) if c["lens"] else ""
        top = ", ".join(f"{short(v)} ({cnt})" for v, cnt in c["vals"].most_common(3)).replace("|", "/")
        out.append(f"| {str(k).replace('|', '/')} | {100 * c['null'] / max(n, 1):.1f} | {len(c['vals'])} | "
                   f"{'yes' if numeric else 'no'} | {mn} | {mx} | {lp50} | {lmax} | {top} |")
    if a.label:
        if a.label not in cols:
            print(f"label column {a.label!r} not found", file=sys.stderr)
            return 2
        out += ["", f"## Label distribution: {a.label}", ""]
        for v, cnt in cols[a.label]["vals"].most_common():
            out.append(f"- {short(v)}: {cnt} ({100 * cnt / max(n, 1):.1f}%)")
        out.append(f"- (missing): {cols[a.label]['null']}")
    text = "\n".join(out) + "\n"
    if a.out:
        with open(a.out, "w", encoding="utf-8") as f:
            f.write(text)
        print(f"wrote {a.out} ({n} rows, {len(cols)} columns)")
    else:
        sys.stdout.write(text)
    return 0


if __name__ == "__main__":
    sys.exit(main())
