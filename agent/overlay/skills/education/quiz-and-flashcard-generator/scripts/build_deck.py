#!/usr/bin/env python3
"""Build quiz/flashcard outputs from items.json.

Always writes (stdlib only): flashcards.csv, quiz.md, answer_key.md.
With --apkg (needs `genanki`): <title>.apkg Anki deck.

Usage:
  python3 build_deck.py items.json --out OUTDIR --title "Deck title" [--apkg] [--seed 42]
"""
import argparse
import csv
import hashlib
import json
import os
import random
import re
import sys

TYPES = {"basic", "mcq", "tf", "cloze"}
CLOZE_RE = re.compile(r"\{\{c\d+::(.*?)(?:::.*?)?\}\}")


def validate(items):
    errors = []
    if not isinstance(items, list) or not items:
        return ["items.json must be a non-empty JSON array"]
    seen = set()
    for i, it in enumerate(items, 1):
        if not isinstance(it, dict):
            errors.append(f"item {i}: must be a JSON object")
            continue
        t = it.get("type")
        front = (it.get("front") or "").strip()
        if t not in TYPES:
            errors.append(f"item {i}: type must be one of {sorted(TYPES)}")
            continue
        if not front:
            errors.append(f"item {i}: empty front")
        key = front.lower()
        if key in seen:
            errors.append(f"item {i}: duplicate front")
        seen.add(key)
        if t == "basic" and not (it.get("back") or "").strip():
            errors.append(f"item {i}: basic needs 'back'")
        if t == "mcq":
            opts = it.get("options") or []
            ans = it.get("answer")
            if len(opts) < 2:
                errors.append(f"item {i}: mcq needs >= 2 options")
            if len(set(map(str, opts))) != len(opts):
                errors.append(f"item {i}: duplicate mcq options")
            if isinstance(ans, bool) or not isinstance(ans, int) or not 0 <= ans < len(opts):
                errors.append(f"item {i}: mcq 'answer' must be a 0-based index into options")
        if t == "tf" and not isinstance(it.get("answer"), bool):
            errors.append(f"item {i}: tf 'answer' must be true/false")
        if t == "cloze" and not CLOZE_RE.search(front):
            errors.append(f"item {i}: cloze needs {{{{c1::...}}}}")
    return errors


def shuffle_mcq(items, seed):
    rng = random.Random(seed)
    for it in items:
        if it["type"] == "mcq":
            opts = list(it["options"])
            correct = opts[it["answer"]]
            rng.shuffle(opts)
            it["options"], it["answer"] = opts, opts.index(correct)


def answer_text(it):
    t = it["type"]
    if t == "basic":
        return it["back"]
    if t == "mcq":
        return f"{chr(65 + it['answer'])}) {it['options'][it['answer']]}"
    if t == "tf":
        return "True" if it["answer"] else "False"
    return ", ".join(CLOZE_RE.findall(it["front"]))


def question_text(it):
    if it["type"] == "cloze":
        return CLOZE_RE.sub("_____", it["front"])
    if it["type"] == "tf":
        return f"True or false: {it['front']}"
    return it["front"]


def write_csv(items, path):
    with open(path, "w", newline="", encoding="utf-8") as f:
        w = csv.writer(f)
        w.writerow(["front", "back", "explanation", "tags", "source"])
        for it in items:
            front = question_text(it)
            if it["type"] == "mcq":
                front += " " + " ".join(f"{chr(65 + j)}) {o}" for j, o in enumerate(it["options"]))
            w.writerow([front, answer_text(it), it.get("explanation", ""),
                        " ".join(it.get("tags", [])), it.get("source", "")])


def write_markdown(items, title, quiz_path, key_path):
    q = [f"# {title}", "", "Name: ____________________   Date: __________", ""]
    k = [f"# {title} - answer key", ""]
    for n, it in enumerate(items, 1):
        q.append(f"**{n}.** {question_text(it)}")
        q.append("")
        if it["type"] == "mcq":
            for j, o in enumerate(it["options"]):
                q.append(f"   {chr(65 + j)}) {o}  ")
            q.append("")
        elif it["type"] in ("basic", "cloze"):
            q += ["   ______________________________________", ""]
        line = f"{n}. **{answer_text(it)}**"
        if it.get("explanation"):
            line += f" - {it['explanation']}"
        if it.get("source"):
            line += f" _(source: {it['source']})_"
        k.append(line)
    with open(quiz_path, "w", encoding="utf-8") as f:
        f.write("\n".join(q) + "\n")
    with open(key_path, "w", encoding="utf-8") as f:
        f.write("\n".join(k) + "\n")


def stable_id(text):
    return int(hashlib.sha1(text.encode()).hexdigest()[:8], 16) | (1 << 30)


def write_apkg(items, title, path):
    try:
        import genanki
    except ImportError:
        sys.exit("genanki not installed: run with `uv run --with genanki python build_deck.py ...`")
    css = ".card{font-family:sans-serif;font-size:20px;text-align:center}.ex{font-size:15px;color:#555}"
    basic = genanki.Model(
        stable_id(title + ":basic"), "Synus Basic",
        fields=[{"name": "Front"}, {"name": "Back"}, {"name": "Extra"}],
        templates=[{"name": "Card 1", "qfmt": "{{Front}}",
                    "afmt": "{{FrontSide}}<hr id=answer>{{Back}}<div class=ex>{{Extra}}</div>"}],
        css=css)
    cloze = genanki.Model(
        stable_id(title + ":cloze"), "Synus Cloze", model_type=genanki.Model.CLOZE,
        fields=[{"name": "Text"}, {"name": "Extra"}],
        templates=[{"name": "Cloze", "qfmt": "{{cloze:Text}}",
                    "afmt": "{{cloze:Text}}<div class=ex>{{Extra}}</div>"}],
        css=css)
    deck = genanki.Deck(stable_id(title), title)
    for it in items:
        extra = it.get("explanation", "")
        if it.get("source"):
            extra += f" (source: {it['source']})"
        tags = [re.sub(r"\s+", "_", t) for t in it.get("tags", [])]
        guid = genanki.guid_for(title, it["front"])
        if it["type"] == "cloze":
            deck.add_note(genanki.Note(model=cloze, fields=[it["front"], extra], tags=tags, guid=guid))
        else:
            front = question_text(it)
            if it["type"] == "mcq":
                front += "<br>" + "<br>".join(f"{chr(65 + j)}) {o}" for j, o in enumerate(it["options"]))
            deck.add_note(genanki.Note(model=basic, fields=[front, answer_text(it), extra], tags=tags, guid=guid))
    genanki.Package(deck).write_to_file(path)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("items")
    ap.add_argument("--out", required=True)
    ap.add_argument("--title", default="Quiz")
    ap.add_argument("--apkg", action="store_true", help="also build an Anki .apkg (needs genanki)")
    ap.add_argument("--seed", type=int, default=42, help="seed for MCQ option shuffling")
    ap.add_argument("--no-shuffle", action="store_true")
    a = ap.parse_args()

    with open(a.items, encoding="utf-8") as f:
        items = json.load(f)
    errors = validate(items)
    if errors:
        print("Validation failed:", *errors, sep="\n  ", file=sys.stderr)
        sys.exit(1)
    if not a.no_shuffle:
        shuffle_mcq(items, a.seed)

    os.makedirs(a.out, exist_ok=True)
    slug = re.sub(r"[^a-z0-9]+", "-", a.title.lower()).strip("-") or "deck"
    outs = [os.path.join(a.out, n) for n in ("flashcards.csv", "quiz.md", "answer_key.md")]
    write_csv(items, outs[0])
    write_markdown(items, a.title, outs[1], outs[2])
    if a.apkg:
        outs.append(os.path.join(a.out, f"{slug}.apkg"))
        write_apkg(items, a.title, outs[-1])

    counts = {}
    for it in items:
        counts[it["type"]] = counts.get(it["type"], 0) + 1
    print(f"{len(items)} items " + ", ".join(f"{k}={v}" for k, v in sorted(counts.items())))
    for p in outs:
        print(os.path.abspath(p))


if __name__ == "__main__":
    main()
