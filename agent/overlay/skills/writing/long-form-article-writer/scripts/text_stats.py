#!/usr/bin/env python3
"""Word count, reading time, Flesch reading ease, long sentences and repeated words.

Usage: text_stats.py FILE.md [--wpm 230] [--long 30]
Stdlib only. Code blocks, link targets and URLs are stripped before counting.
Flesch score is calibrated for English; treat it as a rough signal elsewhere.
"""
import argparse
import collections
import re
import sys

STOP = set(
    "a an the and or but if of to in on for with at by from as is are was were be been "
    "it its this that these those you your we our they their he she his her not no so do "
    "does did can will would should could may might than then there here what which who "
    "how when where why also just more most very into over about".split()
)


def clean(md: str) -> str:
    md = re.sub(r"\A---\n.*?\n---\n", " ", md, flags=re.S)  # YAML front matter
    md = re.sub(r"```.*?```", " ", md, flags=re.S)
    md = re.sub(r"`[^`]*`", " ", md)
    md = re.sub(r"!\[[^\]]*\]\([^)]*\)", " ", md)
    md = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", md)
    md = re.sub(r"https?://\S+", " ", md)
    md = re.sub(r"^\s*([#>*+|-]+|\d+\.)\s*", "", md, flags=re.M)
    return md


def syllables(word: str) -> int:
    w = word.lower()
    n = len(re.findall(r"[aeiouy]+", w))
    if w.endswith("e") and n > 1 and not w.endswith("le"):
        n -= 1
    return max(n, 1)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("file")
    ap.add_argument("--wpm", type=int, default=230)
    ap.add_argument("--long", type=int, default=30, help="flag sentences longer than N words")
    a = ap.parse_args()
    with open(a.file, encoding="utf-8") as f:
        text = clean(f.read())
    sentences = [s.strip() for s in re.split(r"(?<=[.!?])\s+|\n{2,}", text) if re.search(r"\w", s)]
    words = re.findall(r"[^\W\d_]+(?:'[^\W\d_]+)?", text)
    if not words:
        print("no words found")
        return 1
    n_w, n_s = len(words), max(len(sentences), 1)
    n_syl = sum(syllables(w) for w in words)
    flesch = 206.835 - 1.015 * (n_w / n_s) - 84.6 * (n_syl / n_w)
    print(f"words: {n_w}")
    print(f"sentences: {n_s}   avg words/sentence: {n_w / n_s:.1f}")
    print(f"reading time: {max(1, round(n_w / a.wpm))} min at {a.wpm} wpm")
    print(f"flesch reading ease: {flesch:.0f}   (60-70 plain, 30-50 college, <30 hard)")
    longs = [s for s in sentences if len(s.split()) > a.long]
    print(f"sentences over {a.long} words: {len(longs)}")
    for s in longs[:10]:
        s = " ".join(s.split())
        print("  -", s[:140] + ("..." if len(s) > 140 else ""))
    counts = collections.Counter(w.lower() for w in words if w.lower() not in STOP and len(w) > 3)
    print("most repeated:", ", ".join(f"{w}({c})" for w, c in counts.most_common(12)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
