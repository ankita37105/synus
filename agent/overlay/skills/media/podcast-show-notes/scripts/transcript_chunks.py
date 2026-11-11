#!/usr/bin/env python3
"""Group a transcript into timestamped Markdown chunks for summarising.

Input: faster-whisper helper JSON ({"segments": [{start,end,text}]}), .srt or .vtt.
Usage: transcript_chunks.py episode.json [--minutes 5] > chunks.md
Stdlib only.
"""
import argparse
import json
import re
import sys
from pathlib import Path

TS = re.compile(r"(?:(\d+):)?(\d{1,2}):(\d{2})[.,](\d{3})\s*-->\s*(?:(\d+):)?(\d{1,2}):(\d{2})[.,](\d{3})")


def secs(h, m, s, ms):
    return int(h or 0) * 3600 + int(m) * 60 + int(s) + int(ms) / 1000


def load(path):
    text = Path(path).read_text(encoding="utf-8", errors="replace")
    if path.lower().endswith(".json"):
        return [(s["start"], s["text"].strip()) for s in json.loads(text)["segments"]]
    segs, cur_start, buf = [], None, []
    for line in text.splitlines():
        m = TS.search(line)
        if m:
            if cur_start is not None and buf:
                segs.append((cur_start, " ".join(buf)))
            cur_start, buf = secs(*m.groups()[:4]), []
        elif line.strip() and not line.strip().isdigit() and line.strip() != "WEBVTT" and cur_start is not None:
            buf.append(line.strip())
    if cur_start is not None and buf:
        segs.append((cur_start, " ".join(buf)))
    return segs


def fmt(t):
    t = int(t)
    h, r = divmod(t, 3600)
    m, s = divmod(r, 60)
    return f"{h}:{m:02}:{s:02}" if h else f"{m:02}:{s:02}"


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("transcript")
    ap.add_argument("--minutes", type=float, default=5.0)
    a = ap.parse_args()
    segs = load(a.transcript)
    if not segs:
        sys.exit("no segments found")
    size = a.minutes * 60
    chunk, start = [], None
    for t, txt in segs:
        if start is None:
            start = t
        if t - start >= size and chunk:
            print(f"## [{fmt(start)}]\n" + " ".join(chunk) + "\n")
            chunk, start = [], t
        chunk.append(f"({fmt(t)}) {txt}")
    if chunk:
        print(f"## [{fmt(start)}]\n" + " ".join(chunk) + "\n")


if __name__ == "__main__":
    main()
