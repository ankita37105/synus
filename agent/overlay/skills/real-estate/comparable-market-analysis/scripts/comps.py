#!/usr/bin/env python3
"""Score, time-adjust and adjust comparable sales/rents for a subject property (stdlib only).

subject.json example:
  {"price_basis": "sale", "size": 85, "beds": 2, "baths": 1, "type": "flat",
   "condition": 2, "lat": 51.501, "lon": -0.142}
comps CSV columns (header names, case-insensitive):
  id,address,date,price,size,beds,baths,type,condition,lat,lon,source
  date: YYYY-MM-DD; condition: 1=needs work, 2=average, 3=renovated (optional)

Output: scored CSV and a printed low/median/high estimate.
Informational estimate only; not an appraisal.
"""
import argparse
import csv
import json
import math
import statistics
import sys
from datetime import date


def num(v):
    if v is None:
        return None
    s = str(v).strip().replace(",", "")
    if not s:
        return None
    try:
        return float(s)
    except ValueError:
        return None


def haversine_km(lat1, lon1, lat2, lon2):
    r = 6371.0
    p1, p2 = math.radians(lat1), math.radians(lat2)
    dp, dl = p2 - p1, math.radians(lon2 - lon1)
    a = math.sin(dp / 2) ** 2 + math.cos(p1) * math.cos(p2) * math.sin(dl / 2) ** 2
    return 2 * r * math.asin(math.sqrt(a))


def months_between(d1, d2):
    return (d2.year - d1.year) * 12 + (d2.month - d1.month) + (d2.day - d1.day) / 30.0


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--subject", required=True, help="subject JSON file")
    ap.add_argument("--comps", required=True, help="comps CSV file")
    ap.add_argument("--out", help="write scored comps CSV here")
    ap.add_argument("--as-of", default=date.today().isoformat(), help="valuation date YYYY-MM-DD")
    ap.add_argument("--monthly-trend", type=float, default=0.0,
                    help="market change per month as fraction (0.002 = +0.2%%/month), from a public index")
    ap.add_argument("--adjust-bed", type=float, default=0.03, help="fraction per bedroom difference")
    ap.add_argument("--adjust-bath", type=float, default=0.02, help="fraction per bathroom difference")
    ap.add_argument("--adjust-condition", type=float, default=0.05, help="fraction per condition step")
    ap.add_argument("--max-km", type=float, default=None, help="drop comps further than this")
    ap.add_argument("--size-tolerance", type=float, default=0.30, help="keep comps within +-this size fraction")
    ap.add_argument("--top", type=int, default=8, help="use the N most similar comps")
    a = ap.parse_args()

    with open(a.subject) as f:
        subj = json.load(f)
    s_size = num(subj.get("size"))
    if not s_size:
        sys.exit("subject.size is required")
    s_type = str(subj.get("type", "")).strip().lower()
    as_of = date.fromisoformat(a.as_of)

    rows, skipped = [], []
    with open(a.comps, newline="", encoding="utf-8-sig") as f:
        for raw in csv.DictReader(f):
            r = {k.strip().lower(): (v or "").strip() for k, v in raw.items() if k}
            price, size = num(r.get("price")), num(r.get("size"))
            if not price or not size:
                skipped.append((r.get("id", "?"), "missing price/size"))
                continue
            if s_type and r.get("type") and r["type"].lower() != s_type:
                skipped.append((r.get("id", "?"), "type differs"))
                continue
            if abs(size - s_size) / s_size > a.size_tolerance:
                skipped.append((r.get("id", "?"), "size out of tolerance"))
                continue
            dist = None
            if all(num(x) is not None for x in (subj.get("lat"), subj.get("lon"), r.get("lat"), r.get("lon"))):
                dist = haversine_km(num(subj["lat"]), num(subj["lon"]), num(r["lat"]), num(r["lon"]))
                if a.max_km is not None and dist > a.max_km:
                    skipped.append((r.get("id", "?"), f"{dist:.2f} km away"))
                    continue
            try:
                age_m = months_between(date.fromisoformat(r.get("date", "")[:10]), as_of)
            except ValueError:
                age_m = None
            # time adjustment
            factor = (1 + a.monthly_trend) ** age_m if age_m is not None else 1.0
            # feature adjustments: comp inferior to subject -> adjust comp value up
            adj = 0.0
            for key, step in (("beds", a.adjust_bed), ("baths", a.adjust_bath), ("condition", a.adjust_condition)):
                sv, cv = num(subj.get(key)), num(r.get(key))
                if sv is not None and cv is not None:
                    adj += (sv - cv) * step
            ppu = price / size * factor * (1 + adj)
            sim = 100.0
            sim -= abs(size - s_size) / s_size * 100
            if dist is not None:
                sim -= dist * 10
            if age_m is not None:
                sim -= max(age_m, 0) * 1.5
            for key in ("beds", "baths"):
                sv, cv = num(subj.get(key)), num(r.get(key))
                if sv is not None and cv is not None:
                    sim -= abs(sv - cv) * 5
            r.update({
                "distance_km": round(dist, 3) if dist is not None else "",
                "age_months": round(age_m, 1) if age_m is not None else "",
                "time_factor": round(factor, 4),
                "feature_adj_pct": round(adj * 100, 2),
                "adj_price_per_unit": round(ppu, 2),
                "similarity": round(sim, 1),
            })
            rows.append(r)

    rows.sort(key=lambda r: r["similarity"], reverse=True)
    use = rows[: a.top]
    vals = sorted(r["adj_price_per_unit"] for r in use)
    if len(vals) >= 4:
        q = statistics.quantiles(vals, n=4, method="inclusive")
        lo_f, hi_f = q[0] - 1.5 * (q[2] - q[0]), q[2] + 1.5 * (q[2] - q[0])
        kept = [r for r in use if lo_f <= r["adj_price_per_unit"] <= hi_f]
        for r in use:
            r["outlier"] = "" if r in kept else "yes"
        use = kept
    vals = sorted(r["adj_price_per_unit"] for r in use)
    for r in use:
        r["used"] = "yes"

    if a.out:
        fields = list(dict.fromkeys(k for r in rows for k in r))
        with open(a.out, "w", newline="", encoding="utf-8") as f:
            w = csv.DictWriter(f, fieldnames=fields)
            w.writeheader()
            w.writerows(rows)

    print(f"candidates kept: {len(rows)}, skipped: {len(skipped)}, used: {len(vals)}")
    for sid, why in skipped[:20]:
        print(f"  skipped {sid}: {why}")
    if not vals:
        sys.exit("no usable comps; widen radius, time window or size tolerance")
    med = statistics.median(vals)
    lo, hi = (statistics.quantiles(vals, n=4, method="inclusive")[0], statistics.quantiles(vals, n=4, method="inclusive")[2]) if len(vals) >= 4 else (vals[0], vals[-1])
    print(f"adjusted price per unit area: low {lo:,.2f}  median {med:,.2f}  high {hi:,.2f}")
    print(f"subject estimate ({s_size:g} units): low {lo * s_size:,.0f}  median {med * s_size:,.0f}  high {hi * s_size:,.0f}")
    if len(vals) < 5:
        print("WARNING: fewer than 5 comps used; low confidence")
    print("Informational estimate from public data; not an appraisal or financial advice.")


if __name__ == "__main__":
    main()
