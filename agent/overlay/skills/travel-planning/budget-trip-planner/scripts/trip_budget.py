#!/usr/bin/env python3
"""Turn a trip cost sheet (CSV) into totals per category, per day and per person,
with a contingency buffer and optional currency conversion.

CSV columns (header required):
  category,item,amount,currency,unit,qty,status,source
    unit:   trip | night | day | person | person_day   (how amount scales)
    qty:    optional multiplier (default 1)
    status: estimate | quoted | booked                  (default estimate)

Usage:
  trip_budget.py costs.csv --days 7 --nights 6 --people 2 --home EUR \
      --rate USD=0.92 --rate JPY=0.0061 --buffer 10 [--budget 3000] [--json out.json]

Rates are "1 unit of foreign currency = X home currency". Stdlib only.
"""
import argparse
import csv
import json
import sys
from collections import defaultdict


def parse_rates(pairs):
    rates = {}
    for p in pairs or []:
        cur, _, val = p.partition("=")
        if not val:
            sys.exit(f"bad --rate '{p}', expected CUR=VALUE")
        rates[cur.strip().upper()] = float(val)
    return rates


def scale(unit, days, nights, people):
    table = {"trip": 1, "night": nights, "day": days, "person": people, "person_day": people * days}
    if unit not in table:
        sys.exit(f"unknown unit '{unit}' (use: {', '.join(table)})")
    return table[unit]


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("csv")
    ap.add_argument("--days", type=int, required=True)
    ap.add_argument("--nights", type=int)
    ap.add_argument("--people", type=int, default=1)
    ap.add_argument("--home", default="EUR", help="home currency code")
    ap.add_argument("--rate", action="append", help="CUR=VALUE in home currency, repeatable")
    ap.add_argument("--buffer", type=float, default=10.0, help="contingency percent on non-booked costs")
    ap.add_argument("--budget", type=float, help="target total in home currency")
    ap.add_argument("--json", help="write machine-readable summary here")
    a = ap.parse_args()
    nights = a.nights if a.nights is not None else max(a.days - 1, 0)
    rates = parse_rates(a.rate)
    home = a.home.upper()
    rates[home] = 1.0

    by_cat = defaultdict(float)
    by_status = defaultdict(float)
    missing = set()
    rows = 0
    with open(a.csv, newline="", encoding="utf-8-sig") as f:
        for r in csv.DictReader(f):
            if not (r.get("amount") or "").strip():
                continue
            rows += 1
            cur = (r.get("currency") or home).strip().upper()
            if cur not in rates:
                missing.add(cur)
                continue
            qty = float(r.get("qty") or 1)
            mult = scale((r.get("unit") or "trip").strip(), a.days, nights, a.people)
            val = float(r["amount"]) * qty * mult * rates[cur]
            by_cat[(r.get("category") or "Other").strip()] += val
            by_status[(r.get("status") or "estimate").strip().lower()] += val
    if missing:
        sys.exit(f"no --rate given for: {', '.join(sorted(missing))}")

    subtotal = sum(by_cat.values())
    unbooked = subtotal - by_status.get("booked", 0.0)
    buffer = unbooked * a.buffer / 100
    total = subtotal + buffer

    w = max([len(c) for c in by_cat] + [12])
    print(f"Trip: {a.days} days / {nights} nights / {a.people} people, {rows} cost lines, home currency {home}")
    for cat, val in sorted(by_cat.items(), key=lambda x: -x[1]):
        print(f"  {cat:<{w}} {val:>12,.2f}  {val / subtotal * 100 if subtotal else 0:5.1f}%")
    print(f"  {'Subtotal':<{w}} {subtotal:>12,.2f}")
    print(f"  {'Buffer':<{w}} {buffer:>12,.2f}  ({a.buffer:g}% of non-booked {unbooked:,.2f})")
    print(f"  {'TOTAL':<{w}} {total:>12,.2f}")
    print(f"  per person {total / a.people:,.2f} | per day {total / a.days:,.2f} | "
          f"per person-day {total / a.people / a.days:,.2f}")
    print("  by status: " + ", ".join(f"{k} {v:,.2f}" for k, v in sorted(by_status.items())))
    if a.budget is not None:
        diff = a.budget - total
        print(f"  budget {a.budget:,.2f}: {'UNDER' if diff >= 0 else 'OVER'} by {abs(diff):,.2f}")
    if a.json:
        with open(a.json, "w", encoding="utf-8") as f:
            json.dump({"home_currency": home, "days": a.days, "nights": nights, "people": a.people,
                       "rates": rates, "by_category": by_cat, "by_status": by_status,
                       "subtotal": subtotal, "buffer": buffer, "total": total,
                       "budget": a.budget}, f, indent=2)


if __name__ == "__main__":
    main()
