#!/usr/bin/env python3
"""Summarize a costs.csv inventory into normalized monthly totals.

Expected columns (header row): provider,service,plan,billing_cycle,amount,currency,renews_on,project,...
billing_cycle: monthly | yearly | annual | quarterly | weekly | hourly | one-off
amount: price per cycle (hourly: price per hour, assumed 730 h/month)
renews_on: YYYY-MM-DD (optional)

  cost_summary.py costs.csv [--budget 50 --currency EUR] [--renew-days 30] [--json out.json]
"""
import argparse
import csv
import datetime as dt
import json
import sys
from collections import defaultdict

PER_MONTH = {"monthly": 1, "month": 1, "yearly": 1 / 12, "annual": 1 / 12, "annually": 1 / 12,
             "year": 1 / 12, "quarterly": 1 / 3, "weekly": 52 / 12, "hourly": 730, "one-off": 0, "once": 0}


def money(s):
    s = (s or "").strip().replace(" ", "")
    if not s:
        return 0.0
    if "," in s and ("." not in s or s.rfind(",") > s.rfind(".")):
        s = s.replace(".", "").replace(",", ".")  # 12,50 or 1.234,56
    s = s.replace(",", "")
    return float(s.lstrip("$€£"))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("csv")
    ap.add_argument("--budget", type=float, help="monthly budget in --currency")
    ap.add_argument("--currency", help="budget currency (only rows in this currency count toward it)")
    ap.add_argument("--renew-days", type=int, default=30)
    ap.add_argument("--json", help="also write the summary as JSON here")
    a = ap.parse_args()

    with open(a.csv, newline="", encoding="utf-8-sig") as f:
        rows = list(csv.DictReader(f))
    if not rows:
        sys.exit("no rows")

    today = dt.date.today()
    total = defaultdict(float)
    by_provider = defaultdict(float)
    by_project = defaultdict(float)
    renewals, problems = [], []
    for i, r in enumerate(rows, start=2):
        cycle = (r.get("billing_cycle") or "monthly").strip().lower()
        if cycle not in PER_MONTH:
            problems.append(f"line {i}: unknown billing_cycle '{cycle}' (counted as monthly)")
        try:
            amt = money(r.get("amount"))
        except ValueError:
            problems.append(f"line {i}: bad amount '{r.get('amount')}' (skipped)")
            continue
        cur = (r.get("currency") or "?").strip().upper()
        m = amt * PER_MONTH.get(cycle, 1)
        total[cur] += m
        by_provider[(r.get("provider") or "?").strip(), cur] += m
        by_project[(r.get("project") or "-").strip() or "-", cur] += m
        ren = (r.get("renews_on") or "").strip()
        if ren:
            try:
                d = dt.date.fromisoformat(ren)
                if 0 <= (d - today).days <= a.renew_days:
                    renewals.append((d.isoformat(), r.get("provider", ""), r.get("service", ""), amt, cur, cycle))
            except ValueError:
                problems.append(f"line {i}: bad renews_on '{ren}'")

    print("Monthly-equivalent totals:")
    for cur, v in sorted(total.items()):
        print(f"  {cur}: {v:,.2f}")
    print("\nBy provider:")
    for (p, cur), v in sorted(by_provider.items(), key=lambda x: -x[1]):
        print(f"  {p:25} {v:10,.2f} {cur}")
    print("\nBy project:")
    for (p, cur), v in sorted(by_project.items(), key=lambda x: -x[1]):
        print(f"  {p:25} {v:10,.2f} {cur}")
    budget = None
    if a.budget is not None:
        cur = (a.currency or "").upper()
        spent = total.get(cur, 0.0) if cur else sum(total.values())
        pct = 100 * spent / a.budget if a.budget else 0
        status = "OVER" if pct >= 100 else "WARN" if pct >= 80 else "OK"
        budget = {"budget": a.budget, "currency": cur or "mixed", "spent": round(spent, 2), "pct": round(pct, 1), "status": status}
        print(f"\nBudget: {spent:,.2f} / {a.budget:,.2f} {cur or '(mixed currencies!)'} = {pct:.0f}% [{status}]")
        others = [c for c in total if cur and c != cur]
        if others:
            print(f"  note: rows in {', '.join(others)} not counted; convert them with a stated rate")
    print(f"\nRenewals within {a.renew_days} days:")
    for r in sorted(renewals):
        print(f"  {r[0]}  {r[1]} {r[2]}  {r[3]:,.2f} {r[4]} ({r[5]})")
    if not renewals:
        print("  none")
    if problems:
        print("\nData problems:")
        for p in problems:
            print("  " + p)

    if a.json:
        out = {"totals": {k: round(v, 2) for k, v in total.items()},
               "by_provider": [{"provider": p, "currency": c, "monthly": round(v, 2)} for (p, c), v in by_provider.items()],
               "by_project": [{"project": p, "currency": c, "monthly": round(v, 2)} for (p, c), v in by_project.items()],
               "budget": budget, "renewals": renewals, "problems": problems}
        with open(a.json, "w") as f:
            json.dump(out, f, indent=2)


if __name__ == "__main__":
    main()
