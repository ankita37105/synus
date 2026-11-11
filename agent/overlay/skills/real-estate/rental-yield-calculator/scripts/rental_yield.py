#!/usr/bin/env python3
"""Rental property yield / cash-flow / IRR calculator (stdlib only).

Informational only, not financial advice. All figures pre-tax.
Examples:
  python3 rental_yield.py --price 250000 --rent 1400 --deposit-pct 25 --rate 5.2 --term-years 25
  python3 rental_yield.py --inputs props.json --sensitivity --json
"""
import argparse
import json
import sys

# name: (default, help). Percent values are plain numbers (5 = 5%).
FIELDS = {
    "name": ("property", "label for the property"),
    "price": (None, "purchase price (required)"),
    "rent": (None, "monthly rent at full occupancy (required)"),
    "closing_pct": (5.0, "buying costs as percent of price"),
    "closing": (None, "buying costs absolute (overrides closing-pct)"),
    "renovation": (0.0, "upfront renovation / furnishing"),
    "vacancy_pct": (8.3, "vacancy as percent of rent"),
    "mgmt_pct": (0.0, "management fee percent of collected rent"),
    "maint_pct": (5.0, "maintenance percent of collected rent"),
    "fixed_annual": (0.0, "fixed annual costs: insurance, property tax, HOA, licensing"),
    "deposit_pct": (100.0, "deposit percent of price (100 = cash purchase)"),
    "rate": (0.0, "mortgage annual interest rate percent"),
    "term_years": (25.0, "mortgage term in years"),
    "interest_only": (False, "interest-only mortgage"),
    "loan_fees": (0.0, "lender fees paid upfront"),
    "hold_years": (10.0, "hold period for IRR"),
    "rent_growth_pct": (2.0, "annual rent growth percent"),
    "cost_growth_pct": (2.0, "annual fixed-cost growth percent"),
    "value_growth_pct": (2.0, "annual value growth percent"),
    "sell_pct": (3.0, "selling costs percent of sale price"),
}


def monthly_payment(principal, annual_rate, years, interest_only=False):
    if principal <= 0:
        return 0.0
    r = annual_rate / 100 / 12
    if interest_only:
        return principal * r
    n = int(round(years * 12))
    if r == 0:
        return principal / n
    return principal * r / (1 - (1 + r) ** -n)


def balance_after(principal, annual_rate, years, months, interest_only=False):
    if principal <= 0:
        return 0.0
    if interest_only:
        return principal
    r = annual_rate / 100 / 12
    pmt = monthly_payment(principal, annual_rate, years)
    months = min(months, int(round(years * 12)))
    if r == 0:
        return max(principal - pmt * months, 0.0)
    return max(principal * (1 + r) ** months - pmt * ((1 + r) ** months - 1) / r, 0.0)


def irr(cashflows, lo=-0.99, hi=1.0, tol=1e-7):
    def npv(rate):
        return sum(cf / (1 + rate) ** i for i, cf in enumerate(cashflows))

    f_lo, f_hi = npv(lo), npv(hi)
    if f_lo * f_hi > 0:
        return None
    for _ in range(300):
        mid = (lo + hi) / 2
        f_mid = npv(mid)
        if abs(f_mid) < tol:
            return mid
        if f_lo * f_mid < 0:
            hi, f_hi = mid, f_mid
        else:
            lo, f_lo = mid, f_mid
    return (lo + hi) / 2


def compute(p):
    price, rent = p["price"], p["rent"]
    closing = p["closing"] if p.get("closing") is not None else price * p["closing_pct"] / 100
    loan = price * (1 - p["deposit_pct"] / 100)
    cash_in = price - loan + closing + p["renovation"] + p["loan_fees"]
    gross_rent = rent * 12
    effective = gross_rent * (1 - p["vacancy_pct"] / 100)
    var_share = (p["mgmt_pct"] + p["maint_pct"]) / 100
    opex = effective * var_share + p["fixed_annual"]
    noi = effective - opex
    pmt = monthly_payment(loan, p["rate"], p["term_years"], p["interest_only"])
    debt = pmt * 12
    cash_flow = noi - debt
    denom = gross_rent * (1 - var_share)
    be = (p["fixed_annual"] + debt) / denom if denom > 0 else None

    years = max(int(p["hold_years"]), 1)
    r_g, c_g, v_g = p["rent_growth_pct"] / 100, p["cost_growth_pct"] / 100, p["value_growth_pct"] / 100
    flows = [-cash_in]
    for y in range(1, years + 1):
        eff_y = effective * (1 + r_g) ** (y - 1)
        noi_y = eff_y * (1 - var_share) - p["fixed_annual"] * (1 + c_g) ** (y - 1)
        cf = noi_y - debt
        if y == years:
            sale = price * (1 + v_g) ** years
            bal = balance_after(loan, p["rate"], p["term_years"], years * 12, p["interest_only"])
            cf += sale * (1 - p["sell_pct"] / 100) - bal
        flows.append(cf)
    i = irr(flows)

    def pct(x):
        return round(x * 100, 2) if x is not None else None

    return {
        "name": p["name"],
        "cash_invested": round(cash_in, 2),
        "loan": round(loan, 2),
        "monthly_mortgage": round(pmt, 2),
        "gross_annual_rent": round(gross_rent, 2),
        "effective_annual_rent": round(effective, 2),
        "operating_costs": round(opex, 2),
        "noi": round(noi, 2),
        "annual_debt_service": round(debt, 2),
        "annual_cash_flow": round(cash_flow, 2),
        "monthly_cash_flow": round(cash_flow / 12, 2),
        "gross_yield_pct": pct(gross_rent / price),
        "net_yield_pct": pct(noi / (price + closing + p["renovation"])),
        "cap_rate_pct": pct(noi / price),
        "cash_on_cash_pct": pct(cash_flow / cash_in) if cash_in else None,
        "dscr": round(noi / debt, 2) if debt else None,
        "break_even_occupancy_pct": pct(be),
        "irr_pct": pct(i),
        "hold_years": years,
    }


SCENARIOS = [
    ("base", {}),
    ("rent -10%", {"rent": lambda v: v * 0.9}),
    ("rate +1pt", {"rate": lambda v: v + 1}),
    ("vacancy x2", {"vacancy_pct": lambda v: v * 2}),
    ("costs +20%", {"fixed_annual": lambda v: v * 1.2, "maint_pct": lambda v: v * 1.2}),
]


def fill(raw):
    p = {}
    for k, (default, _) in FIELDS.items():
        v = raw.get(k, default)
        if k not in ("name", "interest_only") and v is not None:
            v = float(v)
        p[k] = v
    p["interest_only"] = bool(p["interest_only"])
    for req in ("price", "rent"):
        if p[req] is None:
            sys.exit(f"missing required input: {req}")
    if p["price"] <= 0:
        sys.exit("price must be > 0")
    return p


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--inputs", help="JSON file: object or array of objects using the field names below (underscores)")
    for k, (default, h) in FIELDS.items():
        flag = "--" + k.replace("_", "-")
        if isinstance(default, bool):
            ap.add_argument(flag, action="store_true", default=None, help=h)
        else:
            ap.add_argument(flag, type=str if k == "name" else float, default=None,
                            help=f"{h} (default {default})")
    ap.add_argument("--sensitivity", action="store_true", help="add stress scenarios")
    ap.add_argument("--json", action="store_true", help="print JSON")
    a = ap.parse_args()

    if a.inputs:
        with open(a.inputs) as f:
            data = json.load(f)
        raws = data if isinstance(data, list) else [data]
    else:
        raws = [{k: getattr(a, k) for k in FIELDS if getattr(a, k) is not None}]

    out = []
    for raw in raws:
        base = fill(raw)
        for label, mods in (SCENARIOS if a.sensitivity else SCENARIOS[:1]):
            p = dict(base)
            for k, fn in mods.items():
                p[k] = fn(p[k])
            r = compute(p)
            r["scenario"] = label
            out.append(r)

    if a.json:
        print(json.dumps(out, indent=2))
        return
    for r in out:
        print(f"== {r['name']} [{r['scenario']}]")
        for k, v in r.items():
            if k not in ("name", "scenario"):
                print(f"  {k:26} {v}")
    print("\nInformational only, pre-tax; not financial advice.")


if __name__ == "__main__":
    main()
