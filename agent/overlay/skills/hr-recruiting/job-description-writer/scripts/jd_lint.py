#!/usr/bin/env python3
"""Heuristic bias/clarity lint for job descriptions (stdlib only).

Usage: jd_lint.py FILE [--json] [--max-words N]
Flags are prompts for human review, not verdicts.
"""
import argparse
import json
import re
import sys

MASCULINE = ["aggressive", "assertive", "dominant", "dominate", "fearless", "headstrong",
             "ninja", "rockstar", "rock star", "guru", "superstar", "outspoken",
             "strong-willed", "crush it", "killer", "manpower", "chairman", "salesman",
             "workhorse", "wizard"]
FEMININE = ["nurturing", "sympathetic", "gentle", "pleasant", "sensitive"]
AGE = ["digital native", "young", "youthful", "recent graduate", "recent grad",
       "fresh graduate", "new graduate", "up-and-coming", "overqualified", "energetic"]
ABLEIST = ["must be able to stand", "must be able to lift", "able-bodied", "crazy", "insane",
           "lame", "tone-deaf", "able to see", "able to hear"]
HYPE = ["work hard play hard", "fast-paced", "wear many hats", "like a family", "unicorn",
        "10x", "hit the ground running", "synergy", "self-starter", "go-getter",
        "world-class", "best-in-class", "thrive under pressure"]
EXCLUSIONARY = [r"\bnative (english )?speaker\b", r"\bcitizens? only\b", r"\bculture fit\b"]

PAY_RE = re.compile(
    r"([$€£₹¥]\s*\d|\b(usd|eur|gbp|inr|cad|aud|chf|sgd)\b\s*\d|\d\s*(usd|eur|gbp|inr|cad|aud|chf|sgd)\b"
    r"|\d[\d,.]*\s*k?\s*(-|–|to)\s*[$€£₹¥]?\s*\d[\d,.]*\s*k?\s*(per|/|a)\s*(year|yr|annum|hour|hr|month))")


def find_terms(low, terms):
    hits = {}
    for t in terms:
        n = len(re.findall(r"(?<![\w-])" + re.escape(t) + r"(?![\w-])", low))
        if n:
            hits[t] = n
    return hits


def lint(text, max_words):
    low = text.lower()
    words = re.findall(r"[A-Za-z0-9'+#.-]+", text)
    sentences = [s for s in re.split(r"[.!?]+\s", text) if s.strip()]
    bullets = [line for line in text.splitlines() if re.match(r"\s*([-*+]|\d+\.)\s", line)]
    r = {
        "word_count": len(words),
        "avg_sentence_words": round(len(words) / max(1, len(sentences)), 1),
        "bullet_count": len(bullets),
        "masculine_coded": find_terms(low, MASCULINE),
        "feminine_coded": find_terms(low, FEMININE),
        "age_coded": find_terms(low, AGE),
        "ableist_or_physical": find_terms(low, ABLEIST),
        "hype_jargon": find_terms(low, HYPE),
        "exclusionary": {p: len(re.findall(p, low)) for p in EXCLUSIONARY if re.search(p, low)},
        "years_required": [m.strip() for m in re.findall(r"\b\d+\s*\+?\s*(?:-\s*\d+\s*)?years?\b[^.\n]{0,40}", low)],
        "degree_without_equivalent": bool(re.search(r"\b(bachelor|master|phd|degree)\b", low))
        and not re.search(r"or equivalent", low),
        "missing": [],
        "warnings": [],
    }
    if not PAY_RE.search(low):
        r["missing"].append("pay range")
    if not re.search(r"\b(remote|hybrid|on-site|onsite|in-office|in office)\b", low):
        r["missing"].append("work model / location")
    if not re.search(r"equal (employment )?opportunit|do not discriminate|without regard to|\beeo\b", low):
        r["missing"].append("equal-opportunity statement")
    if not re.search(r"accommodat|adjustment", low):
        r["missing"].append("accommodation / adjustments contact")
    if not re.search(r"\b(apply|application)\b", low):
        r["missing"].append("how to apply")
    if r["word_count"] > max_words:
        r["warnings"].append(f"long: {r['word_count']} words (target <= {max_words})")
    if r["avg_sentence_words"] > 25:
        r["warnings"].append(f"long sentences: avg {r['avg_sentence_words']} words")
    if r["bullet_count"] > 25:
        r["warnings"].append(f"{r['bullet_count']} bullets: trim the lists")
    if r["degree_without_equivalent"]:
        r["warnings"].append("degree mentioned without 'or equivalent experience'")
    if r["years_required"]:
        r["warnings"].append("years-of-experience demands: consider describing the capability instead")
    r["high_priority_flags"] = (len(r["masculine_coded"]) + len(r["age_coded"]) + len(r["ableist_or_physical"])
                                + len(r["exclusionary"]) + len(r["missing"]))
    return r


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("file")
    ap.add_argument("--json", action="store_true", help="machine-readable output")
    ap.add_argument("--max-words", type=int, default=900, help="warn above this length (default 900)")
    a = ap.parse_args()
    with open(a.file, encoding="utf-8", errors="replace") as f:
        r = lint(f.read(), a.max_words)
    r["file"] = a.file
    if a.json:
        json.dump(r, sys.stdout, indent=2, ensure_ascii=False)
        print()
        return
    print(f"{a.file}: {r['word_count']} words, {r['bullet_count']} bullets, avg sentence {r['avg_sentence_words']} words")
    for key in ["masculine_coded", "feminine_coded", "age_coded", "ableist_or_physical", "hype_jargon", "exclusionary"]:
        if r[key]:
            print(f"  {key}: " + ", ".join(f"{k} x{v}" for k, v in r[key].items()))
    for y in r["years_required"]:
        print(f"  years: '{y}'")
    for w in r["warnings"]:
        print(f"  WARN {w}")
    for m in r["missing"]:
        print(f"  MISSING {m}")
    n = r["high_priority_flags"]
    print("OK: no high-priority flags" if n == 0 else f"{n} high-priority flag(s) to review")


if __name__ == "__main__":
    main()
