#!/usr/bin/env python3
"""Heuristic first pass: pull candidate action items out of meeting notes.

Stdlib only. Output is a recall aid for the agent, not the final list.

Usage:
  extract_actions.py notes.txt [more.txt ...] --date 2026-11-11 [--meeting NAME] [--out DIR] [--ics]

Writes DIR/actions.csv and DIR/actions.md (and DIR/actions.ics with --ics).
"""
import argparse
import csv
import datetime as dt
import os
import re
import sys
import uuid

WEEKDAYS = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"]
MONTHS = {m: i for i, m in enumerate(
    ["jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"], 1)}

TRIGGERS = [
    (re.compile(r"^\s*[-*]\s*\[\s\]\s*(.+)"), "checkbox"),
    (re.compile(r"^\s*(?:[-*]\s*)?(?:TODO|ACTION(?: ITEM)?|AI|FOLLOW[- ]?UP|NEXT STEP)S?\s*[:\-]\s*(.+)", re.I), "label"),
    (re.compile(r"\b([A-Z][a-z]+(?: [A-Z][a-z]+)?) (?:will|to|is going to|agreed to|owns|takes) (.+)"), "will"),
    (re.compile(r"\b(?:I'll|I will|we'll|we will) (.+)", re.I), "first-person"),
]
MENTION = re.compile(r"@([A-Za-z][\w.\-]*)")
LEADING_OWNER = re.compile(r"^([A-Z][a-z]+(?: [A-Z][a-z]+)?) (?:will|to|is going to|agreed to|owns|takes) ")
OWNER_PREFIX = re.compile(r"^\s*([A-Z][a-z]+(?: [A-Z][a-z]+)?)\s*[:\-]\s+(.+)")
DUE_PHRASE = re.compile(
    r"\b(?:by|before|until|due|on|deadline[: ]*)\s+"
    r"(\d{4}-\d{2}-\d{2}|today|tomorrow|eod|eow|end of (?:the )?week|next week|"
    r"(?:next )?(?:mon|tues|wednes|thurs|fri|satur|sun)day|"
    r"\d{1,2}(?:st|nd|rd|th)? (?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*|"
    r"(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]* \d{1,2}(?:st|nd|rd|th)?)",
    re.I)
BARE_DUE = re.compile(r"\b(today|tomorrow|eod|eow|end of (?:the )?week|next week)\b", re.I)


def resolve_due(phrase, base):
    """Return ISO date or '' for a due phrase, relative to the meeting date."""
    p = phrase.lower().strip()
    if re.fullmatch(r"\d{4}-\d{2}-\d{2}", p):
        return p
    if p in ("today", "eod"):
        return base.isoformat()
    if p == "tomorrow":
        return (base + dt.timedelta(days=1)).isoformat()
    if p in ("eow", "end of week", "end of the week"):
        return (base + dt.timedelta(days=(4 - base.weekday()) % 7)).isoformat()
    if p == "next week":
        return (base + dt.timedelta(days=7 - base.weekday())).isoformat()  # next Monday
    m = re.fullmatch(r"(next )?(\w+day)", p)
    if m and m.group(2) in WEEKDAYS:
        delta = (WEEKDAYS.index(m.group(2)) - base.weekday()) % 7 or 7
        if m.group(1):
            delta += 7 if delta < 7 else 0
        return (base + dt.timedelta(days=delta)).isoformat()
    m = re.fullmatch(r"(\d{1,2})(?:st|nd|rd|th)? ([a-z]{3})[a-z]*", p) or None
    if m:
        day, mon = int(m.group(1)), MONTHS.get(m.group(2))
    else:
        m = re.fullmatch(r"([a-z]{3})[a-z]* (\d{1,2})(?:st|nd|rd|th)?", p)
        day, mon = (int(m.group(2)), MONTHS.get(m.group(1))) if m else (0, None)
    if mon:
        year = base.year + (1 if mon < base.month else 0)
        try:
            return dt.date(year, mon, day).isoformat()
        except ValueError:
            return ""
    return ""


def extract(path, base):
    rows = []
    with open(path, encoding="utf-8", errors="replace") as fh:
        for lineno, raw in enumerate(fh, 1):
            line = raw.strip()
            if not line or len(line) > 400:
                continue
            kind, text, owner = None, None, ""
            for rx, k in TRIGGERS:
                m = rx.search(line)
                if m:
                    kind = k
                    if k == "will":
                        owner, text = m.group(1), m.group(2)
                    elif k == "first-person":
                        owner, text = "(speaker)", m.group(1)
                    else:
                        text = m.group(1)
                    break
            if not kind:
                continue
            om = OWNER_PREFIX.match(text)
            if om and not owner:
                owner, text = om.group(1), om.group(2)
            wm = None if owner else LEADING_OWNER.match(text)
            if wm:
                owner = wm.group(1)
            mentions = MENTION.findall(line)
            if mentions and not owner:
                owner = ", ".join(dict.fromkeys(mentions))
            dm = DUE_PHRASE.search(line) or BARE_DUE.search(line)
            due_raw = dm.group(1) if dm else ""
            due = resolve_due(due_raw, base) if due_raw else ""
            rows.append({
                "title": text.strip().rstrip("."),
                "owner": owner or "?",
                "due": due or ("?" if not due_raw else f"? ({due_raw})"),
                "status": "open",
                "trigger": kind,
                "source": f"{os.path.basename(path)}:{lineno}",
                "quote": line[:200],
            })
    return rows


def dedupe(rows):
    seen, out = set(), []
    for r in rows:
        key = re.sub(r"\W+", " ", r["title"].lower()).strip()
        if key in seen:
            continue
        seen.add(key)
        out.append(r)
    return out


def write_ics(rows, path, meeting):
    stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    lines = ["BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Synus//meeting-actions//EN"]
    for r in rows:
        if not re.fullmatch(r"\d{4}-\d{2}-\d{2}", r["due"]):
            continue
        d = r["due"].replace("-", "")
        summary = f"{r['title']} ({r['owner']})".replace("\n", " ").replace(",", "\\,").replace(";", "\\;")
        lines += ["BEGIN:VTODO", f"UID:{uuid.uuid4()}@synus", f"DTSTAMP:{stamp}",
                  f"DUE;VALUE=DATE:{d}", f"SUMMARY:{summary[:200]}",
                  f"DESCRIPTION:From {meeting} - {r['source']}", "STATUS:NEEDS-ACTION", "END:VTODO"]
    lines.append("END:VCALENDAR")
    with open(path, "w", encoding="utf-8", newline="") as fh:
        fh.write("\r\n".join(lines) + "\r\n")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("files", nargs="+")
    ap.add_argument("--date", help="meeting date YYYY-MM-DD (default: today)")
    ap.add_argument("--meeting", default="Meeting")
    ap.add_argument("--out", default=".")
    ap.add_argument("--ics", action="store_true", help="also write actions.ics (VTODO) for dated items")
    a = ap.parse_args()
    base = dt.date.fromisoformat(a.date) if a.date else dt.date.today()
    rows = []
    for f in a.files:
        if not os.path.isfile(f):
            sys.exit(f"not a file: {f}")
        rows += extract(f, base)
    rows = dedupe(rows)
    os.makedirs(a.out, exist_ok=True)
    fields = ["title", "owner", "due", "status", "trigger", "source", "quote"]
    with open(os.path.join(a.out, "actions.csv"), "w", encoding="utf-8", newline="") as fh:
        w = csv.DictWriter(fh, fieldnames=fields)
        w.writeheader()
        w.writerows(rows)
    with open(os.path.join(a.out, "actions.md"), "w", encoding="utf-8") as fh:
        fh.write(f"# Candidate actions - {a.meeting} ({base.isoformat()})\n\n")
        fh.write("| # | Action | Owner | Due | Source |\n|---|---|---|---|---|\n")
        for i, r in enumerate(rows, 1):
            fh.write(f"| {i} | {r['title'].replace('|', '/')} | {r['owner']} | {r['due']} | {r['source']} |\n")
    if a.ics:
        write_ics(rows, os.path.join(a.out, "actions.ics"), a.meeting)
    missing = sum(1 for r in rows if r["owner"] == "?" or r["due"].startswith("?"))
    print(f"{len(rows)} candidate actions ({missing} missing owner or due) -> {a.out}/actions.csv, actions.md"
          + (", actions.ics" if a.ics else ""))


if __name__ == "__main__":
    main()
