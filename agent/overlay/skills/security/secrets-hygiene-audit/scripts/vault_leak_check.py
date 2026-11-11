#!/usr/bin/env python3
"""Search files for exact copies of Env-vault secret values.

Reads ~/.synus/secrets/env.json in-process. Prints only label, field, path
and line number -- never the value. Exit 1 if any leak is found.
Usage: vault_leak_check.py [path ...]
Default paths: ~/synus/projects ~/synus/logs ~/synus/outputs ~/.bash_history ~/.zsh_history
"""
import json
import os
import sys

HOME = os.path.expanduser("~")
VAULT = os.path.join(HOME, ".synus", "secrets", "env.json")
NON_SECRET_FIELDS = {"label", "site_url", "username", "notes_public"}
SKIP_DIRS = {"node_modules", ".venv", "venv", "__pycache__", ".next", "dist", "build"}
MAX_FILE = 20 * 1024 * 1024
MIN_LEN = 6


def load_needles():
    try:
        with open(VAULT, encoding="utf-8") as f:
            entries = json.load(f)
    except FileNotFoundError:
        print(f"vault not found: {VAULT}")
        sys.exit(2)
    needles = []
    for e in entries if isinstance(entries, list) else []:
        label = str(e.get("label", "?"))
        for field, val in e.items():
            if field in NON_SECRET_FIELDS or not isinstance(val, str):
                continue
            if len(val) >= MIN_LEN:
                needles.append((label, field, val.encode("utf-8")))
    return needles


def iter_files(paths):
    for p in paths:
        p = os.path.expanduser(p)
        if os.path.isfile(p):
            yield p
        elif os.path.isdir(p):
            for dirpath, dirnames, filenames in os.walk(p):
                dirnames[:] = [d for d in dirnames if d not in SKIP_DIRS]
                for fn in filenames:
                    fp = os.path.join(dirpath, fn)
                    if not os.path.islink(fp):
                        yield fp


def main():
    paths = sys.argv[1:] or [
        os.path.join(HOME, "synus", "projects"),
        os.path.join(HOME, "synus", "logs"),
        os.path.join(HOME, "synus", "outputs"),
        os.path.join(HOME, ".bash_history"),
        os.path.join(HOME, ".zsh_history"),
    ]
    needles = load_needles()
    print(f"checking {len(needles)} secret value(s) from vault (values not shown)")
    vault_real = os.path.realpath(VAULT)
    hits = 0
    scanned = 0
    for fp in iter_files(paths):
        if os.path.realpath(fp) == vault_real:
            continue
        try:
            if os.path.getsize(fp) > MAX_FILE:
                continue
            with open(fp, "rb") as f:
                data = f.read()
        except OSError:
            continue
        scanned += 1
        for label, field, val in needles:
            idx = data.find(val)
            if idx != -1:
                line = data.count(b"\n", 0, idx) + 1
                print(f"LEAK  label={label} field={field} file={fp} line={line}")
                hits += 1
    print(f"scanned {scanned} file(s), {hits} leak(s)")
    if hits:
        print("Scrub the files above and ask the user to rotate the listed labels.")
    return 1 if hits else 0


if __name__ == "__main__":
    sys.exit(main())
