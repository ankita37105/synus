#!/usr/bin/env python3
"""Read-only audit of a markdown knowledge base, plus optional INDEX.md.

Stdlib only (uses PyYAML for frontmatter if installed, else a simple parser).

Usage:
  kb_audit.py KB_DIR [--report audit.md] [--write-index] [--ext .md .markdown .txt]

Reports: note count, missing title/frontmatter, broken [[wikilinks]] and relative
markdown links, orphans, exact duplicates (content hash), likely duplicates
(same normalized title), empty notes, tag census. Never modifies notes;
--write-index only creates/overwrites KB_DIR/INDEX.md.
"""
import argparse
import collections
import hashlib
import os
import re
import sys
import unicodedata
from urllib.parse import unquote

try:
    import yaml  # optional
except ImportError:
    yaml = None

SKIP_DIRS = {".git", ".obsidian", ".trash", "node_modules", ".logseq"}
WIKILINK = re.compile(r"(!?)\[\[([^\]|#^]+)(?:[#^][^\]|]*)?(?:\|[^\]]*)?\]\]")
MDLINK = re.compile(r"(!?)\[[^\]]*\]\(([^)\s]+)(?:\s+\"[^\"]*\")?\)")
INLINE_TAG = re.compile(r"(?:^|\s)#([A-Za-z][\w/\-]*)")
H1 = re.compile(r"^#\s+(.+)$", re.M)
FENCE = re.compile(r"```.*?```", re.S)


def norm(s):
    s = unicodedata.normalize("NFKD", s).encode("ascii", "ignore").decode().lower()
    return re.sub(r"[^a-z0-9]+", " ", s).strip()


def parse_frontmatter(text):
    if not text.startswith("---"):
        return {}, text
    end = text.find("\n---", 3)
    if end == -1:
        return {}, text
    raw, body = text[3:end], text[end + 4:]
    if yaml:
        try:
            data = yaml.safe_load(raw) or {}
            return (data if isinstance(data, dict) else {}), body
        except yaml.YAMLError:
            return {"_invalid": True}, body
    data = {}
    for line in raw.splitlines():
        m = re.match(r"^([A-Za-z_][\w-]*):\s*(.*)$", line)
        if m:
            v = m.group(2).strip()
            if v.startswith("[") and v.endswith("]"):
                v = [x.strip().strip("'\"") for x in v[1:-1].split(",") if x.strip()]
            data[m.group(1)] = v
    return data, body


def walk(root, exts):
    notes, files = [], set()
    for d, dirs, fnames in os.walk(root):
        dirs[:] = [x for x in dirs if x not in SKIP_DIRS]
        for f in fnames:
            rel = os.path.relpath(os.path.join(d, f), root).replace(os.sep, "/")
            files.add(rel)
            if os.path.splitext(f)[1].lower() in exts and rel != "INDEX.md":
                notes.append(rel)
    return sorted(notes), files


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("kb")
    ap.add_argument("--report", help="write markdown report here (default: stdout)")
    ap.add_argument("--write-index", action="store_true")
    ap.add_argument("--ext", nargs="+", default=[".md", ".markdown"])
    a = ap.parse_args()
    root = os.path.abspath(a.kb)
    if not os.path.isdir(root):
        sys.exit(f"not a directory: {root}")
    exts = {e.lower() if e.startswith(".") else "." + e.lower() for e in a.ext}
    notes, files = walk(root, exts)

    by_stem = collections.defaultdict(list)          # wikilinks resolve by filename
    for f in files:
        by_stem[os.path.splitext(os.path.basename(f))[0].lower()].append(f)
        by_stem[os.path.basename(f).lower()].append(f)

    info, inbound = {}, collections.Counter()
    broken, hashes, titles, tags = [], collections.defaultdict(list), collections.defaultdict(list), collections.Counter()
    no_fm, no_title, empty, bad_fm = [], [], [], []

    for rel in notes:
        with open(os.path.join(root, rel), encoding="utf-8", errors="replace") as fh:
            text = fh.read()
        fm, body = parse_frontmatter(text)
        if fm.get("_invalid"):
            bad_fm.append(rel)
        if not text.startswith("---"):
            no_fm.append(rel)
        h1 = H1.search(body)
        title = str(fm.get("title") or (h1.group(1).strip() if h1 else ""))
        if not title:
            no_title.append(rel)
        title = title or os.path.splitext(os.path.basename(rel))[0]
        stripped = body.strip()
        if len(stripped) < 20:
            empty.append(rel)
        hashes[hashlib.sha256(re.sub(r"\s+", " ", stripped).encode()).hexdigest()].append(rel)
        titles[norm(title)].append(rel)
        ftags = fm.get("tags") or []
        if isinstance(ftags, str):
            ftags = [t.strip() for t in re.split(r"[,\s]+", ftags) if t.strip()]
        code_free = FENCE.sub("", body)
        note_tags = {str(t).lstrip("#").lower() for t in ftags} | {t.lower() for t in INLINE_TAG.findall(code_free)}
        tags.update(note_tags)
        info[rel] = (title, sorted(note_tags))

        for embed, target in WIKILINK.findall(code_free):
            t = target.strip().lower()
            hits = by_stem.get(t) or by_stem.get(os.path.basename(t)) or by_stem.get(t + ".md")
            if hits:
                for h in hits:
                    inbound[h] += 1
            else:
                broken.append((rel, f"[[{target}]]"))
        for embed, target in MDLINK.findall(code_free):
            if re.match(r"^[a-z][a-z0-9+.-]*:|^#|^mailto:", target, re.I):
                continue
            path = unquote(target.split("#")[0])
            if not path:
                continue
            resolved = os.path.normpath(os.path.join(os.path.dirname(rel), path)).replace(os.sep, "/")
            if path.startswith("/"):
                resolved = path.lstrip("/")
            if resolved in files:
                inbound[resolved] += 1
            else:
                broken.append((rel, f"({target})"))

    orphans = [n for n in notes if inbound[n] == 0]
    exact_dupes = [v for v in hashes.values() if len(v) > 1]
    title_dupes = [v for k, v in titles.items() if len(v) > 1 and k]

    def section(name, items, fmt=lambda x: x, limit=200):
        out = [f"\n## {name} ({len(items)})\n"]
        out += [f"- {fmt(i)}" for i in items[:limit]]
        if len(items) > limit:
            out.append(f"- ... {len(items) - limit} more")
        return out

    lines = [f"# Knowledge base audit: {root}", "",
             f"- Notes: {len(notes)}  | Other files: {len(files) - len(notes)}",
             f"- Broken links: {len(broken)} | Orphans: {len(orphans)} | Exact duplicate groups: {len(exact_dupes)}",
             f"- Without frontmatter: {len(no_fm)} | Without title: {len(no_title)} | Near-empty: {len(empty)}",
             f"- Distinct tags: {len(tags)}" + ("" if yaml else "  (PyYAML not installed: simple frontmatter parser used)")]
    lines += section("Broken links", broken, lambda x: f"`{x[0]}` -> `{x[1]}`")
    lines += section("Exact duplicates", exact_dupes, lambda g: ", ".join(f"`{x}`" for x in g))
    lines += section("Likely duplicates (same title)", title_dupes, lambda g: ", ".join(f"`{x}`" for x in g))
    lines += section("Invalid frontmatter", bad_fm, lambda x: f"`{x}`")
    lines += section("Without frontmatter", no_fm, lambda x: f"`{x}`", 50)
    lines += section("Without title", no_title, lambda x: f"`{x}`", 50)
    lines += section("Near-empty", empty, lambda x: f"`{x}`", 50)
    lines += section("Orphans (no inbound links)", orphans, lambda x: f"`{x}`", 100)
    lines += section("Tags (count)", tags.most_common(), lambda t: f"{t[0]}: {t[1]}", 100)
    report = "\n".join(lines) + "\n"
    if a.report:
        with open(a.report, "w", encoding="utf-8") as fh:
            fh.write(report)
        print(f"report -> {a.report}")
    else:
        sys.stdout.write(report)

    if a.write_index:
        idx = ["# Index", "", f"{len(notes)} notes. Generated by kb_audit.py; do not edit by hand.", ""]
        by_dir = collections.defaultdict(list)
        for n in notes:
            by_dir[os.path.dirname(n) or "."].append(n)
        idx.append("## By folder")
        for d in sorted(by_dir):
            idx.append(f"\n### {d}\n")
            for n in sorted(by_dir[d], key=lambda x: info[x][0].lower()):
                idx.append(f"- [{info[n][0]}]({n.replace(' ', '%20')})")
        idx.append("\n## By tag")
        tag_map = collections.defaultdict(list)
        for n, (_, ts) in info.items():
            for t in ts:
                tag_map[t].append(n)
        for t in sorted(tag_map):
            idx.append(f"\n### {t}\n")
            idx += [f"- [{info[n][0]}]({n.replace(' ', '%20')})" for n in sorted(tag_map[t])]
        with open(os.path.join(root, "INDEX.md"), "w", encoding="utf-8") as fh:
            fh.write("\n".join(idx) + "\n")
        print(f"index -> {os.path.join(root, 'INDEX.md')}")
    print(f"{len(notes)} notes, {len(broken)} broken links, {len(orphans)} orphans, {len(exact_dupes)} duplicate groups")


if __name__ == "__main__":
    main()
