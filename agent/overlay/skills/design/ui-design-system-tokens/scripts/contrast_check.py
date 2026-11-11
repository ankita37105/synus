#!/usr/bin/env python3
"""WCAG 2.x contrast checker (stdlib only).

Usage:
  contrast_check.py '#6b7280' '#ffffff'   check one pair (fg bg)
  contrast_check.py dist/tokens.css       check text vars against background vars, per theme

CSS mode:
  - Resolves var(--x) references (Style Dictionary outputReferences) to hex values.
  - Each selector block (:root, [data-theme="dark"], ...) is a theme; non-root blocks
    inherit :root values and override them.
  - Vars named *-fg / *-foreground (e.g. --color-primary-fg) are checked against the
    matching base var (--color-primary) when it exists; other *text*/*fg*/*foreground*
    vars are checked against every *bg*/*background*/*surface* var.
  - Alpha in #rrggbbaa is ignored (treated as opaque); check those pairs by eye.
Exit code 1 if any checked pair is below AA (4.5:1), 2 on usage error or if nothing
could be checked.
"""
import re
import sys

HEX_RE = re.compile(r"#[0-9a-fA-F]{3,8}\b")
VAR_RE = re.compile(r"^var\(\s*--([\w-]+)\s*(?:,\s*(.+))?\)$")
DECL_RE = re.compile(r"--([\w-]+)\s*:\s*([^;]+);")
BLOCK_RE = re.compile(r"([^{}]+)\{([^{}]*)\}")
FG_SUFFIX_RE = re.compile(r"^(.*)-(fg|foreground)$")


def parse_hex(h):
    h = h.strip().lstrip("#")
    if len(h) in (3, 4):
        h = "".join(c * 2 for c in h[:3])
    if len(h) not in (6, 8) or not re.fullmatch(r"[0-9a-fA-F]+", h):
        raise ValueError(f"not a hex color: #{h}")
    return tuple(int(h[i:i + 2], 16) / 255 for i in (0, 2, 4))


def luminance(rgb):
    def ch(c):
        return c / 12.92 if c <= 0.04045 else ((c + 0.055) / 1.055) ** 2.4
    r, g, b = (ch(c) for c in rgb)
    return 0.2126 * r + 0.7152 * g + 0.0722 * b


def ratio(a, b):
    hi, lo = sorted((luminance(parse_hex(a)), luminance(parse_hex(b))), reverse=True)
    return (hi + 0.05) / (lo + 0.05)


def verdict(r):
    if r >= 7:
        return "AAA"
    if r >= 4.5:
        return "AA"
    if r >= 3:
        return "LARGE/UI-ONLY"
    return "FAIL"


def resolve(name, raw, depth=0):
    """Return a hex string for var `name`, following var() chains, or None."""
    val = raw.get(name)
    if val is None or depth > 20:
        return None
    val = val.strip()
    m = VAR_RE.match(val)
    if m:
        got = resolve(m.group(1), raw, depth + 1)
        if got is None and m.group(2):
            fb = m.group(2).strip()
            return fb if HEX_RE.fullmatch(fb) else None
        return got
    return val if HEX_RE.fullmatch(val) else None


def themes_from_css(text):
    text = re.sub(r"/\*.*?\*/", "", text, flags=re.S)
    blocks = [(sel.strip(), dict(DECL_RE.findall(body))) for sel, body in BLOCK_RE.findall(text)]
    root = {}
    for sel, decls in blocks:
        if sel == ":root" or sel.endswith(":root") or sel == "html":
            root.update(decls)
    themes = [(":root", root)] if root else []
    for sel, decls in blocks:
        if sel == ":root" or sel.endswith(":root") or sel == "html" or not decls:
            continue
        merged = dict(root)
        merged.update(decls)
        themes.append((sel, merged))
    return themes


def check_theme(raw):
    colors = {}
    for k in raw:
        v = resolve(k, raw)
        if v:
            colors[k] = v
    fgs = {k: v for k, v in colors.items() if re.search(r"(text|fg|foreground)", k)}
    bgs = {k: v for k, v in colors.items() if re.search(r"(bg|background|surface)", k)}
    pairs = []
    for fk, fv in sorted(fgs.items()):
        m = FG_SUFFIX_RE.match(fk)
        if m and m.group(1) in colors and m.group(1) not in fgs:
            pairs.append((fk, fv, m.group(1), colors[m.group(1)]))
            continue
        for bk, bv in sorted(bgs.items()):
            if bk != fk:
                pairs.append((fk, fv, bk, bv))
    return pairs


def check_css(path):
    with open(path, encoding="utf-8") as f:
        themes = themes_from_css(f.read())
    checked = below_aa = 0
    for sel, raw in themes:
        pairs = check_theme(raw)
        if not pairs:
            continue
        print(f"== {sel}")
        for fk, fv, bk, bv in pairs:
            r = ratio(fv, bv)
            checked += 1
            if r < 4.5:
                below_aa += 1
            print(f"{r:5.2f}:1  {verdict(r):14} --{fk} ({fv}) on --{bk} ({bv})")
        print()
    if not checked:
        print("No text/bg color pairs found (names need text|fg|foreground and bg|background|surface, "
              "values hex or var() chains ending in hex). Nothing was checked.")
        return None
    print(f"{checked} pair(s) checked, {below_aa} below AA 4.5:1 "
          "(LARGE/UI-ONLY pairs are fine only for >=24px / >=18.66px bold text, borders and icons)")
    return below_aa


def main():
    args = sys.argv[1:]
    try:
        if len(args) == 2:
            r = ratio(args[0], args[1])
            print(f"{r:.2f}:1  {verdict(r)}")
            sys.exit(0 if r >= 4.5 else 1)
        if len(args) == 1:
            res = check_css(args[0])
            sys.exit(2 if res is None else (1 if res else 0))
    except (ValueError, OSError) as e:
        print(f"error: {e}", file=sys.stderr)
        sys.exit(2)
    print(__doc__)
    sys.exit(2)


if __name__ == "__main__":
    main()
