#!/usr/bin/env python3
"""Fill [[PLACEHOLDER]] fields in a text/markdown template from a JSON object.

Usage: fill_template.py template.md terms.json [-o out.md]
Keys match case-insensitively (client_name fills [[CLIENT_NAME]]).
Exit 0 when every placeholder is filled, 1 when some remain (listed on stderr),
2 on bad input.
"""
import argparse
import json
import re
import sys

PAT = re.compile(r"\[\[([A-Za-z0-9_]+)\]\]")


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("template")
    ap.add_argument("terms")
    ap.add_argument("-o", "--out", help="output file (default: stdout)")
    a = ap.parse_args()
    try:
        with open(a.template, encoding="utf-8") as f:
            text = f.read()
        with open(a.terms, encoding="utf-8") as f:
            terms = json.load(f)
    except (OSError, ValueError) as e:
        print(f"error: {e}", file=sys.stderr)
        return 2
    if not isinstance(terms, dict):
        print("error: terms file must contain a JSON object", file=sys.stderr)
        return 2

    values = {str(k).upper(): str(v) for k, v in terms.items() if v not in (None, "")}
    missing = set()

    def sub(m):
        key = m.group(1).upper()
        if key in values:
            return values[key]
        missing.add(key)
        return m.group(0)

    out = PAT.sub(sub, text)
    used = {k.upper() for k in PAT.findall(text)}
    if a.out:
        with open(a.out, "w", encoding="utf-8") as f:
            f.write(out)
    else:
        sys.stdout.write(out)
    unused = sorted(set(values) - used)
    if unused:
        print("note: unused keys: " + ", ".join(unused), file=sys.stderr)
    if missing:
        print("unfilled placeholders: " + ", ".join(sorted(missing)), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
