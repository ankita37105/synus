---
name: secrets-hygiene-audit
description: "Find leaked or badly stored secrets in projects, git history, logs and file permissions. Use before publishing a repo or after a suspected leak."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [security, secrets, gitleaks, detect-secrets, permissions, vault, leak]
    related_skills: [dependency-vulnerability-scan, server-hardening-checklist, code-review]
---

# Secrets hygiene audit

Use before making a repo public, before sharing outputs, on a schedule, or when the user thinks a key leaked. Scope: `~/synus/` and the Env vault on this server, or a repo the user points at.

The report must never contain a secret value. Show file, line, rule, and a redacted hint (first 4 chars + length) at most.

## Inputs to ask for
- Which projects/repos (default: all `~/synus/projects/*`).
- Will any repo be published? (raises the bar: history must be clean, not just HEAD).

## 1. Vault and file permissions
```bash
python3 <skill-dir>/scripts/perm_check.py      # <skill-dir> = directory containing this SKILL.md
```
`scripts/perm_check.py` checks: `~/.synus/secrets` dir 0700 and `env.json` 0600 owned by you; `.env*` files and SSH private keys not group/world readable; `.env` files ignored by git in each project. It prints paths and modes only. Fix with `chmod 600 <file>` / `chmod 700 <dir>` (safe, your own files).

## 2. Pattern scan of working trees and history
Prefer gitleaks (single Go binary) or detect-secrets (Python):
```bash
# gitleaks: go install github.com/zricethezav/gitleaks/v8@latest   (binary in ~/go/bin)
cd ~/synus/projects/<slug>
gitleaks git . --redact --report-format json --report-path ~/synus/outputs/<slug>/secrets/gitleaks-history.json
gitleaks dir . --redact --report-format json --report-path ~/synus/outputs/<slug>/secrets/gitleaks-tree.json
# alternative: uvx detect-secrets scan --all-files > ~/synus/outputs/<slug>/secrets/detect-secrets.json
```
Always pass `--redact`. Quick fallback with no tools:
```bash
git grep -nIE '(api[_-]?key|secret|passw(or)?d|token)\s*[:=]\s*["'"'"']?[A-Za-z0-9_\-/+]{12,}' $(git rev-list --all) -- . | cut -c1-160 | sed -E 's/([:=]\s*["'"'"']?)[A-Za-z0-9_\-/+]{4,}/\1<redacted>/' | head -50
git log --all --diff-filter=A --name-only --format= | grep -E '(^|/)(\.env|.*\.pem|id_rsa|id_ed25519|.*\.p12|credentials\.json)$' | sort -u
```

## 3. Vault-value leak check (exact matches)
`scripts/vault_leak_check.py` reads `~/.synus/secrets/env.json` in-process and searches files for exact occurrences of every secret value (length 6+), printing only label, field, path and line number:
```bash
python3 <skill-dir>/scripts/vault_leak_check.py ~/synus ~/.bash_history
```
Exit code 1 = at least one leak. It never prints values. Default targets: `~/synus/projects`, `~/synus/logs`, `~/synus/outputs`, shell history.

## 4. Remediate (ask first for anything beyond chmod)
1. A real secret in a working tree: move it to `.env` (mode 600, gitignored) or the Env vault; ship `.env.example` with placeholders.
2. A secret in git history or any pushed commit: treat it as compromised. Tell the user to **rotate it at the provider first**; history rewriting does not un-leak it. Then, only with approval, rewrite with `git filter-repo --replace-text` (`sudo apt-get install git-filter-repo` on Ubuntu 24.04, or `uvx git-filter-repo --replace-text <file>`) and force-push; this rewrites shared history.
3. A vault value in a log or output: scrub that file (ask before deleting files you did not create), and tell the user which label to rotate.
4. Add prevention: `.gitignore` entries (`.env*`, `!.env.example`, `*.pem`, `*.key`), and a pre-commit hook `gitleaks git --pre-commit --staged --redact` if gitleaks is installed.

## Definition of done
- `~/synus/outputs/<slug>/secrets/report.md` per project (or one `~/synus/outputs/secrets-audit/report.md`): scope, tools, findings table (path, line, rule, status: real / false positive with reason / fixed), permission fixes made, labels the user must rotate.
- Zero unexplained findings; rerun of scans is clean or every remaining item is justified.
- No secret value appears in any report, message, or log you wrote (run `vault_leak_check.py` on the outputs dir last).

## Pitfalls
- Test fixtures and example keys trigger false positives; verify before alarming the user, but do not dismiss AWS/Stripe/GitHub-format keys without checking.
- Deleting a file in a new commit leaves it in history.
- `git grep` with `$(git rev-list --all)` can be slow on big repos; cap with `--since` or use gitleaks.
- Do not print the matched line of a real finding into chat "for context".

## Safety
- Never echo, cat, or log vault contents; scripts read the vault in-process only.
- Rotation, history rewrites, force-pushes, and deleting user files: ask first. Rotation is done by the user at the provider unless they explicitly ask otherwise.
- Audit only the user's own repos and this server.
