#!/usr/bin/env python3
"""Validate app store listing assets and copy lengths.

Usage: check_listing_assets.py STORE_DIR

Expected layout (any missing part is skipped with a note):
  STORE_DIR/android/icon.png              512x512
  STORE_DIR/android/feature-graphic.(png|jpg)  1024x500
  STORE_DIR/android/screenshots/*.png|jpg  2-8 files, side 320-3840, aspect <= 2:1
  STORE_DIR/ios/icon.png                  1024x1024, no alpha
  STORE_DIR/ios/screenshots/*.png|jpg     1290x2796 or 1320x2868 (portrait or landscape)
  STORE_DIR/listing.json  {"name": "...", "short_description": "...", "full_description": "...",
                           "subtitle": "...", "promotional_text": "...", "keywords": "..."}
Exits 1 if any check fails. Requires Pillow.
"""
import glob
import json
import os
import sys

try:
    from PIL import Image
except ImportError:
    sys.exit("Pillow is required: pip install pillow (or uv pip install pillow)")

LIMITS = {"name": 30, "subtitle": 30, "short_description": 80, "promotional_text": 170,
          "full_description": 4000, "keywords": 100}
IOS_SIZES = {(1290, 2796), (1320, 2868), (2796, 1290), (2868, 1320), (2064, 2752), (2752, 2064)}
errors = []


def err(msg):
    errors.append(msg)
    print("FAIL", msg)


def ok(msg):
    print("ok  ", msg)


def has_alpha(im):
    if im.mode in ("RGBA", "LA") or (im.mode == "P" and "transparency" in im.info):
        return im.convert("RGBA").getextrema()[3][0] < 255
    return False


def check_exact(path, size, no_alpha=False, max_bytes=None):
    if not os.path.exists(path):
        print("skip", path, "(missing)")
        return
    with Image.open(path) as im:
        if im.size != size:
            err(f"{path}: {im.size[0]}x{im.size[1]}, expected {size[0]}x{size[1]}")
        elif no_alpha and has_alpha(im):
            err(f"{path}: has transparency, must be opaque")
        else:
            ok(f"{path} {im.size[0]}x{im.size[1]}")
    if max_bytes and os.path.getsize(path) > max_bytes:
        err(f"{path}: {os.path.getsize(path)} bytes, max {max_bytes}")


def shots(folder):
    return sorted(f for ext in ("png", "jpg", "jpeg") for f in glob.glob(os.path.join(folder, f"*.{ext}")))


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    root = sys.argv[1]
    a = os.path.join(root, "android")
    check_exact(os.path.join(a, "icon.png"), (512, 512), max_bytes=1024 * 1024)
    fg = [p for p in (os.path.join(a, "feature-graphic.png"), os.path.join(a, "feature-graphic.jpg")) if os.path.exists(p)]
    if fg:
        check_exact(fg[0], (1024, 500), no_alpha=True)
    else:
        print("skip android feature graphic (missing)")
    s = shots(os.path.join(a, "screenshots"))
    if s:
        if not 2 <= len(s) <= 8:
            err(f"android screenshots: {len(s)} files, need 2-8")
        for p in s:
            with Image.open(p) as im:
                w, h = im.size
                if min(w, h) < 320 or max(w, h) > 3840 or max(w, h) / min(w, h) > 2:
                    err(f"{p}: {w}x{h} outside Play limits")
                else:
                    ok(f"{p} {w}x{h}")
    i = os.path.join(root, "ios")
    check_exact(os.path.join(i, "icon.png"), (1024, 1024), no_alpha=True)
    for p in shots(os.path.join(i, "screenshots")):
        with Image.open(p) as im:
            if im.size not in IOS_SIZES:
                err(f"{p}: {im.size[0]}x{im.size[1]} not an accepted iPhone 6.7/6.9 or iPad 13 size")
            elif has_alpha(im):
                err(f"{p}: has transparency")
            else:
                ok(f"{p} {im.size[0]}x{im.size[1]}")
    lj = os.path.join(root, "listing.json")
    if os.path.exists(lj):
        with open(lj, encoding="utf-8") as fh:
            data = json.load(fh)
        for key, limit in LIMITS.items():
            if key in data:
                n = len(data[key])
                (err if n > limit else ok)(f"listing.{key}: {n}/{limit} chars")
    else:
        print("skip listing.json (missing)")
    print(f"\n{len(errors)} problem(s)")
    sys.exit(1 if errors else 0)


if __name__ == "__main__":
    main()
