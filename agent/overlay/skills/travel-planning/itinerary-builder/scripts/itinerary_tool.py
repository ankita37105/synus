#!/usr/bin/env python3
"""Validate an itinerary.json and export it as markdown or iCalendar (.ics).

Usage:
  itinerary_tool.py check itinerary.json
  itinerary_tool.py md    itinerary.json > itinerary.md
  itinerary_tool.py ics   itinerary.json > itinerary.ics

Stdlib only. See SKILL.md for the JSON format.
"""
import datetime as dt
import json
import math
import sys
import uuid

WEEKDAYS = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"]
TRANSIT_KMH = 15.0  # rough door-to-door city speed for straight-line estimate
DETOUR = 1.3


def load(path):
    with open(path, encoding="utf-8") as f:
        data = json.load(f)
    if "days" not in data or not isinstance(data["days"], list):
        sys.exit("error: JSON must contain a 'days' list")
    return data


def hm(s):
    h, m = s.split(":")
    return int(h) * 60 + int(m)


def km(a, b):
    r = 6371.0
    la1, lo1, la2, lo2 = map(math.radians, (a["lat"], a["lon"], b["lat"], b["lon"]))
    x = math.sin((la2 - la1) / 2) ** 2 + math.cos(la1) * math.cos(la2) * math.sin((lo2 - lo1) / 2) ** 2
    return 2 * r * math.asin(math.sqrt(x))


def check(data):
    warnings = []
    prev_date = None
    for d in data["days"]:
        date = dt.date.fromisoformat(d["date"])
        wd = WEEKDAYS[date.weekday()]
        if prev_date and (date - prev_date).days != 1:
            warnings.append(f"{date}: gap or repeat after {prev_date}")
        prev_date = date
        if not d.get("lodging"):
            warnings.append(f"{date}: no lodging set (use 'travel night' if intentional)")
        items = sorted(d.get("items", []), key=lambda i: hm(i["start"]))
        if not items:
            warnings.append(f"{date}: no items")
        for i, it in enumerate(items):
            s, e = hm(it["start"]), hm(it.get("end", it["start"]))
            if e < s:
                warnings.append(f"{date} {it['title']}: ends before it starts")
            if wd in it.get("closed_weekdays", []):
                warnings.append(f"{date} {it['title']}: venue closed on {wd}")
            if not it.get("source"):
                warnings.append(f"{date} {it['title']}: no source URL for hours/prices")
            if i:
                p = items[i - 1]
                pe = hm(p.get("end", p["start"]))
                if s < pe:
                    warnings.append(f"{date}: '{p['title']}' overlaps '{it['title']}'")
                elif all(k in x for x in (p, it) for k in ("lat", "lon")):
                    need = km(p, it) * DETOUR / TRANSIT_KMH * 60
                    if s - pe < need:
                        warnings.append(
                            f"{date}: only {s - pe} min from '{p['title']}' to '{it['title']}', "
                            f"est. {need:.0f} min needed")
    for w in warnings:
        print("WARN", w)
    print(f"{len(data['days'])} days checked, {len(warnings)} warning(s)")
    return 1 if warnings else 0


def to_md(data):
    out = [f"# {data.get('title', 'Itinerary')}", ""]
    tz = data.get("timezone")
    if tz:
        out += [f"All times local ({tz}).", ""]
    for d in data["days"]:
        date = dt.date.fromisoformat(d["date"])
        out.append(f"## {WEEKDAYS[date.weekday()]} {date} - {d.get('base', '')}")
        if d.get("lodging"):
            out.append(f"Night: {d['lodging']}")
        out.append("")
        for it in sorted(d.get("items", []), key=lambda i: hm(i["start"])):
            line = f"- **{it['start']}-{it.get('end', '')}** {it['title']}"
            if it.get("location"):
                line += f" ({it['location']})"
            if "lat" in it and "lon" in it:
                line += (f" [map](https://www.openstreetmap.org/?mlat={it['lat']}&mlon={it['lon']}"
                         f"#map=17/{it['lat']}/{it['lon']})")
            out.append(line)
            for k in ("booking", "notes"):
                if it.get(k):
                    out.append(f"  - {k}: {it[k]}")
        if d.get("backup"):
            out.append(f"- Backup: {d['backup']}")
        out.append("")
    return "\n".join(out)


def esc(s):
    return (str(s).replace("\\", "\\\\").replace(";", r"\;")
            .replace(",", r"\,").replace("\n", r"\n"))


def fold(line):
    b = line.encode("utf-8")
    if len(b) <= 75:
        return line
    parts, cur = [], b""
    for ch in line:
        c = ch.encode("utf-8")
        if len(cur) + len(c) > (75 if not parts else 74):
            parts.append(cur.decode("utf-8"))
            cur = b""
        cur += c
    parts.append(cur.decode("utf-8"))
    return "\r\n ".join(parts)


def to_ics(data):
    tz = data.get("timezone")
    stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    lines = ["BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Synus//itinerary-builder//EN", "CALSCALE:GREGORIAN"]
    for d in data["days"]:
        day = d["date"].replace("-", "")
        for it in d.get("items", []):
            s = it["start"].replace(":", "") + "00"
            e = it.get("end", it["start"]).replace(":", "") + "00"
            tzp = f";TZID={tz}" if tz else ""
            lines += ["BEGIN:VEVENT", f"UID:{uuid.uuid4()}@synus", f"DTSTAMP:{stamp}",
                      f"DTSTART{tzp}:{day}T{s}", f"DTEND{tzp}:{day}T{e}", f"SUMMARY:{esc(it['title'])}"]
            if it.get("location"):
                lines.append(f"LOCATION:{esc(it['location'])}")
            if "lat" in it and "lon" in it:
                lines.append(f"GEO:{it['lat']};{it['lon']}")
            desc = " | ".join(f"{k}: {it[k]}" for k in ("booking", "notes", "source") if it.get(k))
            if desc:
                lines.append(f"DESCRIPTION:{esc(desc)}")
            lines.append("END:VEVENT")
    lines.append("END:VCALENDAR")
    return "\r\n".join(fold(l) for l in lines) + "\r\n"


def main():
    if len(sys.argv) != 3 or sys.argv[1] not in ("check", "md", "ics"):
        sys.exit(__doc__)
    data = load(sys.argv[2])
    if sys.argv[1] == "check":
        sys.exit(check(data))
    out = to_md(data) + "\n" if sys.argv[1] == "md" else to_ics(data)
    sys.stdout.buffer.write(out.encode("utf-8"))  # binary keeps the CRLF required by RFC 5545


if __name__ == "__main__":
    main()
