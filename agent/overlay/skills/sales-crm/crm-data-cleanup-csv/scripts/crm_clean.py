#!/usr/bin/env python3
"""Clean and deduplicate a CRM contacts/leads CSV export. Stdlib only.

Usage:
  crm_clean.py export.csv --out outdir/ [--default-cc 1] [--encoding utf-8-sig]
               [--delimiter ,] [--map "E-mail Address=email,Org=company"]

What it does (never edits the input file):
  * maps common header aliases to canonical names (email, first_name, last_name,
    full_name, company, title, phone, website, country, ...); unknown columns kept
  * trims whitespace, collapses inner spaces, removes zero-width characters
  * lower-cases and syntax-checks emails, flags role addresses (info@, sales@)
  * normalizes phones to +<digits> (E.164-like) when a country code is known
  * normalizes websites to a bare domain; fills missing domain from email
  * deduplicates: same email, else same (name, company/domain); merges groups,
    keeping the first non-empty value per field and noting conflicts

Writes outdir/clean.csv, outdir/duplicates.csv (removed rows with kept_row id),
outdir/issues.csv (row, field, issue, value) and prints a summary.
"""
import argparse
import csv
import io
import re
import sys
import unicodedata
from collections import Counter
from pathlib import Path

ALIASES = {
    "email": ["email", "e-mail", "email address", "e-mail address", "work email", "primary email", "mail"],
    "first_name": ["first name", "firstname", "given name", "first"],
    "last_name": ["last name", "lastname", "surname", "family name", "last"],
    "full_name": ["name", "full name", "contact name", "contact"],
    "company": ["company", "company name", "organization", "organisation", "account", "account name", "org"],
    "title": ["title", "job title", "position", "role"],
    "phone": ["phone", "phone number", "telephone", "tel", "mobile", "mobile phone", "work phone"],
    "website": ["website", "web site", "url", "company website", "domain", "company domain"],
    "country": ["country", "country/region", "nation"],
    "city": ["city", "town"],
    "owner": ["owner", "contact owner", "lead owner"],
    "status": ["status", "lead status", "lifecycle stage", "stage"],
}
ROLE_PREFIXES = {"info", "sales", "contact", "hello", "admin", "support", "office", "team", "marketing", "noreply", "no-reply"}
EMAIL_RE = re.compile(r"^[a-z0-9.!#$%&'*+/=?^_`{|}~-]+@[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$")
COMPANY_SUFFIX = re.compile(r"\b(inc|llc|ltd|limited|gmbh|corp|corporation|co|plc|sa|sas|bv|pty|ag|srl|pvt)\b\.?", re.I)
ZERO_WIDTH = dict.fromkeys([0x200B, 0x200C, 0x200D, 0xFEFF, 0x00A0], " ")  # zero-width chars, BOM, nbsp


def clean_text(v):
    v = (v or "").translate(ZERO_WIDTH)
    v = unicodedata.normalize("NFC", v)
    return re.sub(r"\s+", " ", v).strip()


def canon_header(h, custom):
    key = clean_text(h).lower().replace("_", " ")
    if key in custom:
        return custom[key]
    for canon, names in ALIASES.items():
        if key in names or key == canon.replace("_", " "):
            return canon
    return re.sub(r"[^a-z0-9]+", "_", key).strip("_") or "col"


def norm_domain(v):
    v = v.lower().strip()
    v = re.sub(r"^[a-z]+://", "", v)
    v = v.split("/")[0].split("?")[0].split(":")[0]
    return v[4:] if v.startswith("www.") else v


def norm_phone(v, default_cc):
    if not v:
        return v, None
    ext = ""
    m = re.search(r"(?:ext\.?|x|#)\s*(\d+)\s*$", v, re.I)
    if m:
        ext, v = m.group(1), v[: m.start()]
    plus = v.strip().startswith("+") or v.strip().startswith("00")
    digits = re.sub(r"\D", "", v)
    if v.strip().startswith("00"):
        digits = digits[2:]
    if not plus:
        if not default_cc:
            return digits + (f" x{ext}" if ext else ""), "no country code (use --default-cc)"
        digits = default_cc + digits.lstrip("0")
    issue = None if 8 <= len(digits) <= 15 else "phone length looks wrong"
    return "+" + digits + (f" x{ext}" if ext else ""), issue


def name_case(v):
    if not v or (v != v.upper() and v != v.lower()):
        return v  # keep deliberate casing like "McDonald" or "van der Berg"
    return " ".join(p[:1].upper() + p[1:].lower() if len(p) > 1 else p.upper() for p in v.split(" "))


def company_key(v):
    v = COMPANY_SUFFIX.sub("", v.lower())
    return re.sub(r"[^a-z0-9]+", "", v)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("csv")
    ap.add_argument("--out", required=True)
    ap.add_argument("--default-cc", default="", help="country calling code for numbers without one, e.g. 1, 44, 91")
    ap.add_argument("--encoding", default="utf-8-sig")
    ap.add_argument("--delimiter", default="", help="auto-detected if empty")
    ap.add_argument("--map", default="", help='extra header mapping: "Source Header=canonical,Other=email"')
    a = ap.parse_args()

    custom = {}
    for pair in filter(None, (p.strip() for p in a.map.split(","))):
        src, _, dst = pair.partition("=")
        custom[clean_text(src).lower().replace("_", " ")] = dst.strip()

    raw = Path(a.csv).read_text(encoding=a.encoding, errors="replace")
    delim = a.delimiter
    if not delim:
        try:
            delim = csv.Sniffer().sniff(raw[:20000], delimiters=",;\t|").delimiter
        except csv.Error:  # single-column or ambiguous file
            delim = ","
    reader = csv.reader(io.StringIO(raw, newline=""), delimiter=delim)
    header = next(reader, None)
    if not header:
        sys.exit(f"{a.csv}: empty file or no header row")
    cols = [canon_header(h, custom) for h in header]
    seen = Counter()
    for i, c in enumerate(cols):  # keep duplicate column names unique
        seen[c] += 1
        if seen[c] > 1:
            cols[i] = f"{c}_{seen[c]}"

    issues, rows = [], []
    for n, rec in enumerate(reader, start=2):  # n = record number (header = 1); equals the line number unless fields contain newlines
        if not any(x.strip() for x in rec):
            continue
        if len(rec) != len(cols):
            issues.append((n, "*", f"expected {len(cols)} fields, got {len(rec)}", ""))
            rec = (rec + [""] * len(cols))[: len(cols)]
        r = {c: clean_text(v) for c, v in zip(cols, rec)}
        r["_row"] = n
        if r.get("email"):
            e = r["email"].lower().strip("<>;,. ").replace("mailto:", "")
            r["email"] = e
            if not EMAIL_RE.match(e):
                issues.append((n, "email", "invalid syntax", e))
            elif e.split("@")[0] in ROLE_PREFIXES:
                issues.append((n, "email", "role address", e))
        for f in ("first_name", "last_name", "full_name"):
            if r.get(f):
                r[f] = name_case(r[f])
        if not r.get("full_name") and (r.get("first_name") or r.get("last_name")):
            r["full_name"] = clean_text(f"{r.get('first_name', '')} {r.get('last_name', '')}")
        if "phone" in r:
            r["phone"], issue = norm_phone(r["phone"], a.default_cc)
            if issue:
                issues.append((n, "phone", issue, r["phone"]))
        if r.get("website"):
            r["website"] = norm_domain(r["website"])
        if not r.get("website") and EMAIL_RE.match(r.get("email", "")):
            r["website"] = r["email"].split("@")[1]  # may be a freemail domain; flagged below
        if r.get("website") in {"gmail.com", "yahoo.com", "hotmail.com", "outlook.com", "icloud.com", "aol.com", "proton.me", "protonmail.com"}:
            issues.append((n, "website", "freemail domain, not a company site", r["website"]))
            r["website"] = ""
        if not r.get("email") and not r.get("phone"):
            issues.append((n, "*", "no email or phone", ""))
        rows.append(r)

    kept, dupes, by_key = [], [], {}
    for r in rows:
        keys = []
        if r.get("email"):
            keys.append("e:" + r["email"])
        ident = (r.get("full_name") or "").lower()
        org = r.get("website") or company_key(r.get("company", ""))
        if ident and org:
            keys.append(f"n:{ident}|{org}")
        hit = next((by_key[k] for k in keys if k in by_key), None)
        if hit is None:
            kept.append(r)
            for k in keys:
                by_key[k] = r
            continue
        for f, v in r.items():
            if f.startswith("_") or not v:
                continue
            if not hit.get(f):
                hit[f] = v
            elif hit[f] != v:
                issues.append((r["_row"], f, f"conflict with kept row {hit['_row']}, kept first", v))
        for k in keys:
            by_key.setdefault(k, hit)
        dupes.append({**r, "kept_row": hit["_row"]})

    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    fields = ["_row"] + [c for c in cols if c != "_row"]
    extra = [c for c in ("full_name", "website") if c not in fields]
    fields += extra
    with open(out / "clean.csv", "w", newline="", encoding="utf-8") as fh:
        w = csv.DictWriter(fh, fieldnames=fields, extrasaction="ignore")
        w.writeheader()
        w.writerows(kept)
    with open(out / "duplicates.csv", "w", newline="", encoding="utf-8") as fh:
        w = csv.DictWriter(fh, fieldnames=fields + ["kept_row"], extrasaction="ignore")
        w.writeheader()
        w.writerows(dupes)
    with open(out / "issues.csv", "w", newline="", encoding="utf-8") as fh:
        w = csv.writer(fh)
        w.writerow(["row", "field", "issue", "value"])
        w.writerows(issues)

    print(f"delimiter={delim!r} columns={cols}")
    print(f"input rows: {len(rows)}  kept: {len(kept)}  duplicates merged: {len(dupes)}  issues: {len(issues)}")
    for (field, issue), cnt in Counter((i[1], i[2].split(',')[0]) for i in issues).most_common(10):
        print(f"  {cnt:5d}  {field}: {issue}")
    print(f"wrote {out/'clean.csv'}, {out/'duplicates.csv'}, {out/'issues.csv'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
