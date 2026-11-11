#!/usr/bin/env python3
"""Rule-based ticket triage: tag, prioritize and summarize a ticket export (CSV or JSON).

Stdlib only. Usage:
  python3 triage_tickets.py tickets.csv --rules rules.csv --out work/
  python3 triage_tickets.py tickets.json --text-cols subject,body --id-col id

rules.csv columns: pattern,tag,priority  (pattern = case-insensitive regex; priority optional:
urgent|high|normal|low). All matching rules add their tag; the highest matching priority wins.
A template rules.csv is written if the file does not exist.

Outputs in --out: tickets_tagged.csv, tag_counts.csv, untagged_sample.csv, and a printed summary.
"""
import argparse
import collections
import csv
import json
import os
import re
import sys

PRIORITY_ORDER = {"urgent": 0, "high": 1, "normal": 2, "low": 3}

TEMPLATE_RULES = [
    (r"charged? twice|double charge|overcharg|unauthori[sz]ed (charge|payment)", "billing-dispute", "high"),
    (r"chargeback|dispute(d)? with (my )?bank|fraud", "chargeback-fraud", "urgent"),
    (r"refund|money back|reimburs", "refund", "normal"),
    (r"cancel|unsubscribe|close my account", "cancellation", "normal"),
    (r"invoice|receipt|\bvat\b|billing address", "billing-docs", "low"),
    (r"where is my (order|package)|tracking|not (arrived|delivered)|late delivery", "shipping", "normal"),
    (r"damaged|defective|wrong item", "damaged-wrong-item", "high"),
    (r"can.?t (log ?in|sign ?in)|password|\b2fa\b|locked out|reset link", "login-access", "high"),
    (r"hacked|someone (else )?(logged|accessed)|data (breach|leak)|phishing", "security", "urgent"),
    (r"delete my (data|account)|gdpr|ccpa|data request|personal data", "privacy-request", "high"),
    (r"error|bug|crash|not working|\b500\b|\b404\b", "bug", "normal"),
    (r"outage|site is down|nothing loads|not loading", "outage", "urgent"),
    (r"feature request|would be (nice|great)|please add|suggestion", "feature-request", "low"),
    (r"lawyer|legal action|\bsue\b|attorney|court", "legal-threat", "urgent"),
    (r"terrible|worst|unacceptable|furious|angry|scam", "angry", "high"),
]

ID_GUESSES = ["id", "ticket_id", "ticket id", "number", "#"]
TEXT_GUESSES = ["subject", "title", "description", "body", "message", "first_message", "content", "text"]


def load_rows(path):
    low = path.lower()
    if low.endswith(".jsonl"):
        with open(path, encoding="utf-8") as f:
            return [json.loads(line) for line in f if line.strip()]
    if low.endswith(".json"):
        with open(path, encoding="utf-8") as f:
            data = json.load(f)
        if isinstance(data, dict):  # e.g. {"tickets": [...]}
            data = next((v for v in data.values() if isinstance(v, list)), [])
        return [r for r in data if isinstance(r, dict)]
    with open(path, encoding="utf-8-sig", newline="") as f:
        header = f.readline()
        f.seek(0)
        # Pick the delimiter from the header line only: ticket bodies are full of
        # commas/semicolons that mislead csv.Sniffer on the first few KB.
        counts = {d: header.count(d) for d in ",;\t|"}
        delim = max(counts, key=counts.get) if any(counts.values()) else ","
        return list(csv.DictReader(f, delimiter=delim))


def load_rules(path):
    if not os.path.exists(path):
        os.makedirs(os.path.dirname(os.path.abspath(path)), exist_ok=True)
        with open(path, "w", newline="", encoding="utf-8") as f:
            w = csv.writer(f)
            w.writerow(["pattern", "tag", "priority"])
            w.writerows(TEMPLATE_RULES)
        print(f"wrote template rules: {path} (edit it, then re-run)", file=sys.stderr)
    rules = []
    with open(path, encoding="utf-8-sig", newline="") as f:
        for i, r in enumerate(csv.DictReader(f), start=2):
            pat = (r.get("pattern") or "").strip()
            tag = (r.get("tag") or "").strip()
            if not pat or not tag or pat.startswith("#"):
                continue
            prio = (r.get("priority") or "").strip().lower()
            if prio and prio not in PRIORITY_ORDER:
                sys.exit(f"{path}:{i}: unknown priority {prio!r}")
            try:
                rx = re.compile(pat, re.IGNORECASE)
            except re.error as e:
                sys.exit(f"{path}:{i}: bad regex {pat!r}: {e}")
            rules.append((rx, tag, prio or None))
    return rules


def pick_cols(cols, wanted, guesses):
    if wanted:
        missing = [c for c in wanted if c not in cols]
        if missing:
            sys.exit(f"columns not found: {missing}; available: {cols}")
        return wanted
    low = {c.lower().strip(): c for c in cols}
    return [low[g] for g in guesses if g in low]


def flat(text, n):
    return re.sub(r"\s+", " ", text).strip()[:n]


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("input", help="ticket export (.csv, .json, .jsonl)")
    ap.add_argument("--rules", default="work/triage_rules.csv")
    ap.add_argument("--out", default="work")
    ap.add_argument("--text-cols", help="comma-separated columns to match on (default: auto)")
    ap.add_argument("--id-col", help="ticket id column (default: auto)")
    ap.add_argument("--default-priority", default="normal", choices=list(PRIORITY_ORDER))
    ap.add_argument("--sample", type=int, default=50, help="rows in untagged_sample.csv")
    a = ap.parse_args()

    rows = load_rows(a.input)
    if not rows:
        sys.exit("no rows found")
    cols = list(rows[0].keys())
    text_cols = pick_cols(cols, a.text_cols.split(",") if a.text_cols else None, TEXT_GUESSES)
    if not text_cols:
        sys.exit(f"could not detect text columns; pass --text-cols. available: {cols}")
    id_cols = pick_cols(cols, [a.id_col] if a.id_col else None, ID_GUESSES)
    id_col = id_cols[0] if id_cols else None
    rules = load_rules(a.rules)
    print(f"rows={len(rows)} text_cols={text_cols} id_col={id_col} rules={len(rules)}", file=sys.stderr)

    os.makedirs(a.out, exist_ok=True)
    tag_counts = collections.Counter()
    prio_counts = collections.Counter()
    untagged, out_rows = [], []
    for n, r in enumerate(rows, start=1):
        text = " ".join(str(r.get(c) or "") for c in text_cols)
        tags, prio = [], None
        for rx, tag, p in rules:
            if rx.search(text):
                if tag not in tags:
                    tags.append(tag)
                if p and (prio is None or PRIORITY_ORDER[p] < PRIORITY_ORDER[prio]):
                    prio = p
        prio = prio or a.default_priority
        tag_counts.update(tags or ["untagged"])
        prio_counts[prio] += 1
        tid = r.get(id_col) if id_col else n
        if not tags:
            untagged.append({"ticket_id": tid, "text": flat(text, 300)})
        out_rows.append({"ticket_id": tid, "auto_tags": ";".join(tags), "auto_priority": prio,
                         "text_preview": flat(text, 160)})

    def write(name, fields, data):
        with open(os.path.join(a.out, name), "w", newline="", encoding="utf-8") as f:
            w = csv.DictWriter(f, fieldnames=fields)
            w.writeheader()
            w.writerows(data)

    total = len(rows)
    write("tickets_tagged.csv", ["ticket_id", "auto_tags", "auto_priority", "text_preview"], out_rows)
    write("tag_counts.csv", ["tag", "tickets", "share"],
          [{"tag": t, "tickets": c, "share": f"{c / total:.1%}"} for t, c in tag_counts.most_common()])
    write("untagged_sample.csv", ["ticket_id", "text"], untagged[: a.sample])

    print(f"tickets: {total}")
    print("priority: " + ", ".join(f"{p}={prio_counts[p]}" for p in PRIORITY_ORDER if prio_counts[p]))
    print(f"untagged: {len(untagged)} ({len(untagged) / total:.1%})")
    for t, c in tag_counts.most_common(15):
        print(f"  {t:<22} {c:>6}  {c / total:.1%}")
    print(f"wrote {a.out}/tickets_tagged.csv, tag_counts.csv, untagged_sample.csv")


if __name__ == "__main__":
    main()
