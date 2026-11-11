#!/usr/bin/env python3
"""Render and lint transactional order email templates (Jinja2).

Layout expected:
  templates/<name>.html.j2   HTML version
  templates/<name>.txt.j2    plain-text version (required)
  samples/<name>.json        sample data for that template (falls back to samples/default.json)

Usage:
  uv pip install jinja2
  render_preview.py --templates templates --samples samples --out previews
Writes previews/<name>.html and previews/<name>.txt and prints lint results.
Exit code 1 if any template fails (missing variable, missing text version, too large, http links).
"""
import argparse
import json
import pathlib
import re
import sys

try:
    from jinja2 import Environment, FileSystemLoader, StrictUndefined, select_autoescape
except ImportError:
    sys.exit("jinja2 is required: uv pip install jinja2")

GMAIL_CLIP_BYTES = 102_000


def lint(name, html, text):
    problems = []
    if len(html.encode()) > GMAIL_CLIP_BYTES:
        problems.append(f"HTML is {len(html.encode())} bytes; Gmail clips above ~102 KB")
    if re.search(r"""href=["']http://""", html):
        problems.append("http:// link found; use https://")
    if re.search(r"\{\{|\{%|\}\}", html + text):
        problems.append("unrendered template syntax left in output")
    if "<img" in html and re.search(r"<img(?![^>]*\balt=)", html):
        problems.append("<img> without alt text")
    account_mail = re.search(r"password|account|reset|verify|welcome", name, re.I)
    if not account_mail and not re.search(r"order|bestell|commande|pedido", text, re.I):
        problems.append("text version never mentions the order; check it is complete")
    return problems


def main():
    ap = argparse.ArgumentParser(description="Render and lint order email templates")
    ap.add_argument("--templates", default="templates")
    ap.add_argument("--samples", default="samples")
    ap.add_argument("--out", default="previews")
    a = ap.parse_args()

    tdir, sdir, out = pathlib.Path(a.templates), pathlib.Path(a.samples), pathlib.Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    env = Environment(loader=FileSystemLoader(str(tdir)), undefined=StrictUndefined,
                      autoescape=select_autoescape(["html", "html.j2"]))
    names = sorted(p.name[:-len(".html.j2")] for p in tdir.glob("*.html.j2"))
    if not names:
        sys.exit(f"no *.html.j2 templates in {tdir}")

    failed = 0
    for name in names:
        sample = sdir / f"{name}.json"
        if not sample.exists():
            sample = sdir / "default.json"
        problems = []
        try:
            data = json.loads(sample.read_text(encoding="utf-8"))
            html = env.get_template(f"{name}.html.j2").render(**data)
            txt_path = tdir / f"{name}.txt.j2"
            if txt_path.exists():
                text = env.get_template(f"{name}.txt.j2").render(**data)
            else:
                text = ""
                problems.append("missing plain-text version")
            (out / f"{name}.html").write_text(html, encoding="utf-8")
            (out / f"{name}.txt").write_text(text, encoding="utf-8")
            problems += lint(name, html, text)
        except Exception as e:  # undefined variable, bad JSON, template syntax error
            problems.append(f"{type(e).__name__}: {e}")
        status = "OK" if not problems else "FAIL"
        failed += bool(problems)
        print(f"{status}\t{name}" + "".join(f"\n\t- {p}" for p in problems))
    print(f"templates={len(names)} failed={failed} previews={out}")
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
