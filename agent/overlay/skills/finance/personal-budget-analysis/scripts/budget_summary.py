#!/usr/bin/env python3
"""Categorize bank/card CSV exports and summarize spend by month and category.

Stdlib only. Usage:
  budget_summary.py export1.csv [export2.csv ...] --rules rules.csv --out outdir/

Writes outdir/transactions_categorized.csv and outdir/monthly_by_category.csv and
creates a starter rules.csv (pattern,category; regex, first match wins) if missing.
After normalization expenses are negative; use --flip-sign for exports that show
purchases as positive. Run one file at a time when formats differ.
"""
import argparse
import csv
import re
import sys
from collections import defaultdict
from datetime import datetime
from pathlib import Path

DEFAULT_RULES = [
    ("SALARY|PAYROLL|DIRECT DEP", "Income"),
    ("RENT|MORTGAGE", "Housing"),
    ("ELECTRIC|WATER|GAS BILL|INTERNET|MOBILE|TELECOM", "Utilities"),
    ("GROCER|SUPERMARKET|ALDI|LIDL|TESCO|WALMART|COSTCO|KROGER", "Groceries"),
    ("RESTAURANT|CAFE|COFFEE|STARBUCKS|MCDONALD|UBER EATS|DOORDASH|DELIVEROO|SWIGGY|ZOMATO", "Dining"),
    ("UBER|LYFT|METRO|TRANSIT|TRAIN|BUS |PARKING", "Transport"),
    ("SHELL|EXXON|CHEVRON|FUEL|PETROL", "Fuel"),
    ("PHARMA|CLINIC|HOSPITAL|DENTAL|DOCTOR", "Health"),
    ("INSURANCE", "Insurance"),
    ("NETFLIX|SPOTIFY|DISNEY|YOUTUBE|APPLE\\.COM|ICLOUD|PRIME|SUBSCRIPTION|PATREON", "Subscriptions"),
    ("AMAZON|EBAY|ETSY|TARGET|IKEA", "Shopping"),
    ("AIRLINE|AIRBNB|HOTEL|BOOKING\\.COM|EXPEDIA", "Travel"),
    ("FEE|INTEREST|OVERDRAFT", "Fees/Interest"),
    ("TRANSFER|PAYMENT THANK YOU|CARD PAYMENT", "Transfers"),
]
DATE_FORMATS = ["%Y-%m-%d", "%d/%m/%Y", "%m/%d/%Y", "%d.%m.%Y", "%d-%m-%Y", "%Y/%m/%d",
                "%d %b %Y", "%b %d, %Y", "%m/%d/%y", "%d/%m/%y"]
HINTS = {
    "date": ["date", "transaction date", "posted date", "booking date", "value date"],
    "desc": ["description", "details", "narrative", "payee", "merchant", "memo", "name", "reference"],
    "amount": ["amount", "value", "transaction amount"],
    "debit": ["debit", "withdrawal", "paid out", "money out"],
    "credit": ["credit", "deposit", "paid in", "money in"],
}
NON_SPEND = ("Transfers", "Income")


def find_col(headers, key, override):
    if override:
        if override not in headers:
            sys.exit(f"column {override!r} not in {headers}")
        return override
    low = {h.lower().strip(): h for h in headers}
    for hint in HINTS[key]:
        if hint in low:
            return low[hint]
    for h in headers:
        if any(hint in h.lower() for hint in HINTS[key]):
            return h
    return None


def parse_amount(s, decimal_comma):
    s = (s or "").strip().replace(" ", "").replace(" ", "")
    if not s:
        return 0.0
    neg = (s.startswith("(") and s.endswith(")")) or s.endswith("-") or s.startswith("-")
    s = re.sub(r"[^0-9,.]", "", s)
    if decimal_comma:
        s = s.replace(".", "").replace(",", ".")
    else:
        s = s.replace(",", "")
    v = float(s or 0)
    return -v if neg else v


def parse_date(s, fmt):
    s = (s or "").strip()
    for f in ([fmt] if fmt else DATE_FORMATS):
        try:
            return datetime.strptime(s, f).date()
        except ValueError:
            pass
    try:
        return datetime.fromisoformat(s[:10]).date()
    except ValueError:
        return None


def load_rules(path):
    p = Path(path)
    if not p.exists():
        p.parent.mkdir(parents=True, exist_ok=True)
        with p.open("w", newline="", encoding="utf-8") as f:
            w = csv.writer(f)
            w.writerow(["pattern", "category"])
            w.writerows(DEFAULT_RULES)
        print(f"created starter rules file {p} - edit it and re-run")
    with p.open(newline="", encoding="utf-8") as f:
        return [(re.compile(r["pattern"], re.I), r["category"]) for r in csv.DictReader(f) if r.get("pattern")]


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("files", nargs="+")
    ap.add_argument("--rules", default="rules.csv")
    ap.add_argument("--out", default=".")
    for k in ("date", "desc", "amount", "debit", "credit"):
        ap.add_argument(f"--{k}-col")
    ap.add_argument("--date-format", help="strptime format, e.g. %%d/%%m/%%Y (check a day > 12)")
    ap.add_argument("--decimal-comma", action="store_true", help="amounts like 1.234,56")
    ap.add_argument("--flip-sign", action="store_true", help="purchases are positive in the export")
    ap.add_argument("--delimiter", help="default: sniffed")
    a = ap.parse_args()

    rules = load_rules(a.rules)
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    rows, kept, dupes, bad = [], defaultdict(int), 0, 0
    for fn in a.files:
        text = Path(fn).read_text(encoding="utf-8-sig", errors="replace")
        try:
            delim = a.delimiter or csv.Sniffer().sniff(text[:4096], delimiters=",;\t|").delimiter
        except csv.Error:
            delim = ","
        reader = csv.DictReader(text.splitlines(), delimiter=delim)
        h = reader.fieldnames or []
        dc, sc = find_col(h, "date", a.date_col), find_col(h, "desc", a.desc_col)
        ac = find_col(h, "amount", a.amount_col)
        dbc, crc = find_col(h, "debit", a.debit_col), find_col(h, "credit", a.credit_col)
        # Split debit/credit mode only when asked for, when two distinct debit and credit
        # columns exist, or when there is no amount column. Otherwise a "Debit/Credit"
        # indicator column or a "Credit Card" column would hide the real Amount column.
        if dbc and dbc == crc:  # one combined indicator column such as "Debit/Credit"
            dbc = crc = None
        if a.amount_col:
            split = False
        elif a.debit_col or a.credit_col:
            split = True
        elif dbc and crc and (not ac or ac in (dbc, crc)):  # e.g. "Debit Amount" + "Credit Amount"
            split = True
        else:
            split = not ac
        if not split:
            dbc = crc = None
        if not dc or not sc or not (ac or dbc or crc):
            sys.exit(f"{fn}: could not detect columns in {h}; pass --date-col/--desc-col/--amount-col")
        n, in_file, prior = 0, defaultdict(int), dict(kept)
        for r in reader:
            d = parse_date(r.get(dc), a.date_format)
            if d is None:
                bad += 1
                continue
            if dbc or crc:
                amt = (abs(parse_amount(r.get(crc), a.decimal_comma)) if crc else 0.0) \
                    - (abs(parse_amount(r.get(dbc), a.decimal_comma)) if dbc else 0.0)
            else:
                amt = parse_amount(r.get(ac), a.decimal_comma)
            if a.flip_sign:
                amt = -amt
            desc = " ".join((r.get(sc) or "").upper().split())
            key = (d, round(amt, 2), desc)
            # Same-file repeats are real (two coffees); only drop overlap with earlier files.
            in_file[key] += 1
            if in_file[key] <= prior.get(key, 0):
                dupes += 1
                continue
            kept[key] += 1
            cat = next((c for rx, c in rules if rx.search(desc)), "Uncategorized")
            rows.append({"date": d.isoformat(), "month": d.strftime("%Y-%m"), "description": desc,
                         "amount": round(amt, 2), "category": cat, "source_file": Path(fn).name})
            n += 1
        cols = ac if not (dbc or crc) else f"debit={dbc!r} credit={crc!r}"
        print(f"{fn}: {n} rows (delimiter {delim!r}, date={dc!r}, desc={sc!r}, amount={cols})")
    if not rows:
        sys.exit("no rows parsed")
    rows.sort(key=lambda r: r["date"])
    with (out / "transactions_categorized.csv").open("w", newline="", encoding="utf-8") as f:
        w = csv.DictWriter(f, fieldnames=list(rows[0]))
        w.writeheader()
        w.writerows(rows)

    pivot = defaultdict(lambda: defaultdict(float))
    for r in rows:
        pivot[r["category"]][r["month"]] += r["amount"]
    months = sorted({r["month"] for r in rows})
    with (out / "monthly_by_category.csv").open("w", newline="", encoding="utf-8") as f:
        w = csv.writer(f)
        w.writerow(["category"] + months + ["total"])
        for cat in sorted(pivot, key=lambda c: sum(pivot[c].values())):
            vals = [round(pivot[cat].get(m, 0.0), 2) for m in months]
            w.writerow([cat] + vals + [round(sum(vals), 2)])

    # Net spend per category (refunds reduce spend); income excludes transfers.
    by_cat = defaultdict(float)
    for r in rows:
        if r["category"] not in NON_SPEND:
            by_cat[r["category"]] -= r["amount"]
    total_spend = sum(by_cat.values())
    income = sum(r["amount"] for r in rows if r["category"] == "Income")
    unc = by_cat.get("Uncategorized", 0.0)
    print(f"\n{len(rows)} transactions, {dupes} overlapping rows from earlier files skipped, {bad} unparseable dates skipped, "
          f"months {months[0]}..{months[-1]}")
    print(f"income {income:,.2f}  net spend {total_spend:,.2f}  net {income - total_spend:,.2f}")
    if income > 0:
        print(f"savings rate {(income - total_spend) / income:.1%}")
    print(f"uncategorized net spend {unc:,.2f} ({(unc / total_spend if total_spend else 0):.1%})")
    print("\ntop categories:")
    for c, v in sorted(by_cat.items(), key=lambda x: -x[1])[:10]:
        share = v / total_spend if total_spend else 0
        print(f"  {c:<16} {v:>12,.2f}  {share:.1%}")
    unc_desc = defaultdict(float)
    for r in rows:
        if r["category"] == "Uncategorized":
            unc_desc[r["description"][:40]] -= r["amount"]
    if unc_desc:
        print("\nlargest uncategorized descriptions (add rules for these):")
        for d, v in sorted(unc_desc.items(), key=lambda x: -abs(x[1]))[:10]:
            print(f"  {v:>10,.2f}  {d}")
    print(f"\nwrote {out / 'transactions_categorized.csv'} and {out / 'monthly_by_category.csv'}")


if __name__ == "__main__":
    main()
