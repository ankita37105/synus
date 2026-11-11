#!/usr/bin/env python3
"""Match bank credits to open invoices and build a receivables aging report.

Stdlib only. Usage:
  ar_match.py invoices.csv bank.csv [--as-of YYYY-MM-DD] [--out reports/] [--window-days 60]

invoices.csv needs: invoice_no, issue_date, due_date, total, status (paid invoices are skipped);
optional: client_id, currency, paid_amount.
bank.csv needs: date, description, amount (ISO dates, credits positive, '.' decimals);
normalize other formats first. Writes matches.csv, unmatched_payments.csv, aging.csv.
Matching: (1) invoice number found in the description = "exact"; (2) same amount, paid
on/after issue date and within --window-days = "amount" (review before marking paid).
Nothing is modified in the input files.
"""
import argparse
import csv
import re
import sys
from datetime import date
from decimal import Decimal, InvalidOperation
from pathlib import Path

BUCKETS = [("current", None, 0), ("1-30", 1, 30), ("31-60", 31, 60), ("61-90", 61, 90), ("90+", 91, None)]


def dec(s):
    try:
        return Decimal(str(s).replace(",", "").strip() or "0").quantize(Decimal("0.01"))
    except InvalidOperation:
        sys.exit(f"bad amount {s!r}")


def d(s):
    return date.fromisoformat(str(s).strip()[:10])


def read(path):
    with open(path, newline="", encoding="utf-8-sig") as f:
        return list(csv.DictReader(f))


def write(path, rows, fields):
    with open(path, "w", newline="", encoding="utf-8") as f:
        w = csv.DictWriter(f, fieldnames=fields)
        w.writeheader()
        w.writerows(rows)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("invoices")
    ap.add_argument("bank")
    ap.add_argument("--as-of", default=date.today().isoformat())
    ap.add_argument("--out", default=".")
    ap.add_argument("--window-days", type=int, default=60)
    a = ap.parse_args()
    as_of = d(a.as_of)
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)

    invs = []
    for r in read(a.invoices):
        if (r.get("status") or "").strip().lower() in ("paid", "void", "cancelled", "credited"):
            continue
        open_amt = dec(r["total"]) - dec(r.get("paid_amount") or 0)
        if open_amt <= 0:
            continue
        invs.append({**r, "_open": open_amt, "_issue": d(r["issue_date"]), "_due": d(r["due_date"]), "_matched": False})

    credits = [r for r in read(a.bank) if dec(r["amount"]) > 0]
    matches, unmatched = [], []
    for p in credits:
        amt, pdate, desc = dec(p["amount"]), d(p["date"]), (p.get("description") or "")
        hit, how = None, ""
        for inv in invs:
            if not inv["_matched"] and re.search(r"(?<![\w-])" + re.escape(inv["invoice_no"]) + r"(?![\w-])", desc, re.I):
                hit, how = inv, "exact"
                break
        if hit is None:
            cands = [i for i in invs if not i["_matched"] and i["_open"] == amt
                     and 0 <= (pdate - i["_issue"]).days <= a.window_days]
            if len(cands) == 1:
                hit, how = cands[0], "amount"
            elif len(cands) > 1:
                how = "ambiguous: " + " ".join(i["invoice_no"] for i in cands)
        if hit is None:
            unmatched.append({"date": p["date"], "description": desc, "amount": str(amt), "note": how})
            continue
        hit["_matched"] = True
        diff = amt - hit["_open"]
        action = "review" if how != "exact" or diff != 0 else "mark paid"
        hit["_pending"] = action
        matches.append({"invoice_no": hit["invoice_no"], "client_id": hit.get("client_id", ""),
                        "open_amount": str(hit["_open"]), "paid_date": p["date"], "paid_amount": str(amt),
                        "difference": str(diff), "match": how, "action": action})

    # Only clean exact matches leave the aging report. Matches flagged "review" (partial
    # payments, amount-only matches) stay in with their full open amount until the user confirms.
    aging, totals = [], {b[0]: Decimal("0") for b in BUCKETS}
    for inv in invs:
        if inv.get("_pending") == "mark paid":
            continue
        overdue = (as_of - inv["_due"]).days
        bucket = next(n for n, lo, hi in BUCKETS
                      if (lo is None and overdue <= hi) or (hi is None and overdue >= lo)
                      or (lo is not None and hi is not None and lo <= overdue <= hi))
        totals[bucket] += inv["_open"]
        aging.append({"invoice_no": inv["invoice_no"], "client_id": inv.get("client_id", ""),
                      "currency": inv.get("currency", ""), "due_date": inv["due_date"],
                      "days_overdue": max(overdue, 0), "bucket": bucket, "open_amount": str(inv["_open"]),
                      "pending_match": "review" if inv.get("_pending") else ""})
    aging.sort(key=lambda r: -r["days_overdue"])

    write(out / "matches.csv", matches, ["invoice_no", "client_id", "open_amount", "paid_date", "paid_amount",
                                         "difference", "match", "action"])
    write(out / "unmatched_payments.csv", unmatched, ["date", "description", "amount", "note"])
    write(out / "aging.csv", aging, ["invoice_no", "client_id", "currency", "due_date", "days_overdue",
                                     "bucket", "open_amount", "pending_match"])
    print(f"as of {as_of}: {len(invs)} open invoices, {len(credits)} bank credits")
    print(f"matched {len(matches)} ({sum(m['match'] == 'exact' for m in matches)} exact, "
          f"{sum(m['action'] == 'review' for m in matches)} need review), unmatched credits {len(unmatched)}")
    print("aging (open incl. matches pending review): " + ", ".join(f"{k} {v:,.2f}" for k, v in totals.items()))
    if len({i.get('currency', '') for i in invs}) > 1:
        print("warning: multiple currencies; aging totals mix currencies - split by currency column")
    print(f"wrote {out / 'matches.csv'}, {out / 'unmatched_payments.csv'}, {out / 'aging.csv'}")


if __name__ == "__main__":
    main()
