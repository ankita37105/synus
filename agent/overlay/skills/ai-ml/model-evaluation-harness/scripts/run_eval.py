#!/usr/bin/env python3
"""Run a JSONL eval suite against an OpenAI-compatible chat endpoint (stdlib only).

Case line: {"id", "input", "expected", "check", "tags"?}
check: exact | contains | not_contains | regex | json_field:<key> | judge (recorded, not scored)

Usage:
  python3 run_eval.py cases.jsonl --base-url http://127.0.0.1:11434/v1 --model qwen2.5:7b \
      [--system-file system.txt] [--api-key-env OPENAI_API_KEY] [--out runs/x.jsonl] [--limit N]
The API key is read from the named environment variable, never from argv, and never printed.
"""
import argparse
import collections
import json
import math
import os
import re
import sys
import time
import urllib.error
import urllib.request


def norm(s):
    return re.sub(r"\s+", " ", str(s)).strip().lower()


def score(case, output):
    check = case.get("check", "contains")
    exp = case.get("expected", "")
    if check == "exact":
        return norm(output) == norm(exp)
    if check == "contains":
        return norm(exp) in norm(output)
    if check == "not_contains":
        return norm(exp) not in norm(output)
    if check == "regex":
        try:
            return re.search(str(exp), output, re.S | re.I) is not None
        except re.error:
            return False
    if check.startswith("json_field:"):
        key = check.split(":", 1)[1]
        m = re.search(r"\{.*\}", output, re.S)
        try:
            obj = json.loads(m.group(0)) if m else None
        except json.JSONDecodeError:
            return False
        return isinstance(obj, dict) and norm(obj.get(key, "")) == norm(exp)
    return None  # judge or unknown: needs separate grading


def wilson(k, n, z=1.96):
    if n == 0:
        return (0.0, 0.0)
    p = k / n
    d = 1 + z * z / n
    c = p + z * z / (2 * n)
    r = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n))
    return ((c - r) / d, (c + r) / d)


def call(base, model, system, user, key, timeout, temperature):
    msgs = ([{"role": "system", "content": system}] if system else []) + [{"role": "user", "content": user}]
    body = json.dumps({"model": model, "messages": msgs, "temperature": temperature}).encode()
    req = urllib.request.Request(base.rstrip("/") + "/chat/completions", data=body,
                                 headers={"Content-Type": "application/json"})
    if key:
        req.add_header("Authorization", "Bearer " + key)
    with urllib.request.urlopen(req, timeout=timeout) as r:
        data = json.load(r)
    return data["choices"][0]["message"].get("content") or "", data.get("usage") or {}


def pct(xs, q):
    if not xs:
        return 0.0
    xs = sorted(xs)
    return xs[min(len(xs) - 1, int(round(q * (len(xs) - 1))))]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("cases")
    ap.add_argument("--base-url", required=True)
    ap.add_argument("--model", required=True)
    ap.add_argument("--system-file")
    ap.add_argument("--api-key-env")
    ap.add_argument("--out")
    ap.add_argument("--limit", type=int, default=0)
    ap.add_argument("--timeout", type=int, default=300)
    ap.add_argument("--temperature", type=float, default=0.0)
    a = ap.parse_args()

    key = os.environ.get(a.api_key_env, "") if a.api_key_env else ""
    if a.api_key_env and not key:
        print(f"env var {a.api_key_env} is empty", file=sys.stderr)
        return 2
    system = open(a.system_file, encoding="utf-8").read() if a.system_file else ""
    with open(a.cases, encoding="utf-8") as f:
        cases = [json.loads(l) for l in f if l.strip()]
    if a.limit:
        cases = cases[:a.limit]

    out = open(a.out, "w", encoding="utf-8") if a.out else None
    lat, scored, passed, errors = [], 0, 0, 0
    tags = collections.defaultdict(lambda: [0, 0])
    tokens = 0
    for c in cases:
        t0 = time.time()
        try:
            text, usage = call(a.base_url, a.model, system, c["input"], key, a.timeout, a.temperature)
            err = None
        except (OSError, KeyError, IndexError, TypeError, AttributeError, ValueError) as e:  # URLError/HTTPError/timeouts/resets are OSError
            text, usage, err = "", {}, type(e).__name__ + ": " + str(e)[:200]
            errors += 1
        dt = time.time() - t0
        lat.append(dt)
        tokens += usage.get("total_tokens", 0) or 0
        ok = False if err else score(c, text)
        if ok is not None:
            scored += 1
            passed += bool(ok)
            for t in c.get("tags", []) or ["untagged"]:
                tags[t][0] += bool(ok)
                tags[t][1] += 1
        rec = {"id": c.get("id"), "pass": ok, "latency_s": round(dt, 3), "output": text,
               "expected": c.get("expected"), "check": c.get("check", "contains"), "error": err}
        if out:
            out.write(json.dumps(rec, ensure_ascii=False) + "\n")
        print(f"{c.get('id')}: {'PASS' if ok else ('n/a' if ok is None else 'FAIL')} ({dt:.1f}s)", file=sys.stderr)
    if out:
        out.close()

    lo, hi = wilson(passed, scored)
    print(f"\nmodel={a.model} cases={len(cases)} scored={scored} errors={errors}")
    print(f"pass rate: {passed}/{scored} = {100 * passed / max(scored, 1):.1f}% (95% CI {100 * lo:.1f}-{100 * hi:.1f}%)")
    print(f"latency p50={pct(lat, 0.5):.2f}s p95={pct(lat, 0.95):.2f}s total_tokens={tokens}")
    for t, (k, n) in sorted(tags.items()):
        print(f"  tag {t}: {k}/{n} = {100 * k / max(n, 1):.1f}%")
    return 0


if __name__ == "__main__":
    sys.exit(main())
