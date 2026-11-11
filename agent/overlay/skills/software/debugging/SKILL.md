---
name: debugging
description: "Find the root cause of a bug with a reproducible loop before changing code; includes server and process triage."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [debugging, troubleshooting, logs, root-cause]
    related_skills: [testing, code-review, systematic-debugging]
---

# Debugging

Rule: no fix without a reproduction and a stated root cause. (The built-in `systematic-debugging` skill covers the long form; this is the working checklist.)

## Loop
1. **Reproduce**: get the exact command, input and error. Make a script or failing test that goes red on the symptom. If you cannot reproduce, say so and gather more data instead of guessing.
2. **Shrink**: remove inputs, code and config until the smallest failing case remains. `git bisect run <script>` when "it worked before".
3. **Observe, do not assume**: read the full error and stack top to bottom; add logging at boundaries; print types and values; check versions (`python -V`, `node -v`), env vars (names only, never values of secrets), working directory, permissions.
4. **Hypothesize**: write one sentence "X happens because Y"; design a check that could prove it wrong; run it.
5. **Fix the cause**, minimal change. Keep the failing test as a regression test.
6. **Verify**: the repro is green, the full suite is green, the neighbors still work. Remove debug prints.

## Server and process triage
```bash
systemctl --user status <svc> --no-pager ; journalctl --user -u <svc> -n 100 --no-pager
ss -ltnp | grep :<port>            # who owns the port
ps aux --sort=-%mem | head         # memory hogs
df -h ; du -sh ~/* 2>/dev/null | sort -h | tail   # disk
free -h ; uptime                   # load
curl -sv http://127.0.0.1:<port>/healthz 2>&1 | head -30
docker ps -a ; docker logs --tail 100 <name>
```
Common causes: port already in use, wrong working dir, missing env var, permissions on a file, disk full, OOM kill (`dmesg | grep -i kill`, may need sudo), DNS/TLS cert expiry, proxy pointing at the wrong port, stale build artifact.

## Anti-patterns
Shotgun edits; fixing the symptom (try/except: pass); changing several things per run; trusting an old log; blaming the library before checking your input.

## Report
State: symptom, root cause, the fix, evidence it works, and anything similar that could break.
