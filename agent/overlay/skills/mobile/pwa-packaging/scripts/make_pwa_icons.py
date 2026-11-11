#!/usr/bin/env python3
"""Generate PWA icons from one square source image.

Usage: make_pwa_icons.py SOURCE OUT_DIR [--bg "#ffffff"]
Writes icon-192.png, icon-512.png, maskable-512.png, apple-touch-icon.png (180), favicon-32.png.
Requires Pillow (pip install pillow).
"""
import argparse
import os
import sys

try:
    from PIL import Image
except ImportError:
    sys.exit("Pillow is required: pip install pillow (or uv pip install pillow)")


def fit(src, size, pad_ratio=0.0, bg=None):
    canvas = Image.new("RGBA", (size, size), bg or (0, 0, 0, 0))
    inner = max(1, int(size * (1 - 2 * pad_ratio)))
    img = src.copy()
    img.thumbnail((inner, inner), Image.LANCZOS)
    canvas.paste(img, ((size - img.width) // 2, (size - img.height) // 2), img)
    return canvas


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("source")
    ap.add_argument("out_dir")
    ap.add_argument("--bg", default="#ffffff", help="background for maskable and apple icons")
    a = ap.parse_args()
    src = Image.open(a.source).convert("RGBA")
    if src.width != src.height:
        print(f"warning: source is {src.width}x{src.height}, not square; it will be letterboxed", file=sys.stderr)
    os.makedirs(a.out_dir, exist_ok=True)
    outputs = {
        "icon-192.png": fit(src, 192),
        "icon-512.png": fit(src, 512),
        # maskable safe zone is the centred circle of 80% diameter; 20% padding keeps a square logo (almost) inside it
        "maskable-512.png": fit(src, 512, pad_ratio=0.2, bg=a.bg),
        "apple-touch-icon.png": fit(src, 180, pad_ratio=0.06, bg=a.bg).convert("RGB"),
        "favicon-32.png": fit(src, 32),
    }
    for name, im in outputs.items():
        path = os.path.join(a.out_dir, name)
        im.save(path, optimize=True)
        print(path)


if __name__ == "__main__":
    main()
