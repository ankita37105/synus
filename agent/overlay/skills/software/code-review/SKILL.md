---
name: code-review
description: "Review code or a diff for correctness, security, performance and maintainability with a prioritized report."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [review, quality, security, git]
    related_skills: [testing, debugging]
---

# Code review

## Get the change
`git diff <base>...HEAD --stat` then `git diff <base>...HEAD`. For a whole repo: `git ls-files | head -200`, read entry points and hot paths first. Run the tests and linter before opining.

## Review in this order
1. **Does it do what was asked?** Compare with the requirement; look for missing cases.
2. **Correctness**: off-by-one, null/empty, time zones, concurrency/races, error paths, resource cleanup, integer/float money.
3. **Security**: injection (SQL, shell, template), authz per object, secrets in code/logs, unsafe deserialization, path traversal, SSRF, CSRF, dependency risk (`pip-audit`, `npm audit`), over-broad CORS.
4. **Tests**: do they fail without the change? edge cases? no tests that assert nothing.
5. **Performance**: N+1 queries, unbounded loops/lists, missing indexes, blocking calls in async code.
6. **Maintainability**: naming, duplication, dead code, function size, comments that explain why.

## Report format
```
Verdict: approve | approve with nits | changes requested
Blocking (must fix):  - file:line  problem -> suggested fix
Important:            - ...
Nits:                 - ...
What is good:         - one or two lines
Verified: tests run (result), lint (result), what I did not check
```
Rules: cite file and line; one issue per bullet; suggest the fix; separate facts from taste; do not rewrite style the project's linter already governs; never claim "no issues" without saying what was checked.
