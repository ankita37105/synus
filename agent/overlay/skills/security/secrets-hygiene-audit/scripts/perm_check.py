#!/usr/bin/env python3
"""Check permissions on the Synus vault, .env files and SSH keys.

Prints paths and modes only, never file contents. Exit 1 if any problem.
Usage: perm_check.py [root ...]   (default roots: ~/synus/projects ~/.ssh)
"""
import os
import stat
import subprocess
import sys

HOME = os.path.expanduser("~")
problems = 0


def mode(path):
    return stat.S_IMODE(os.stat(path).st_mode)


def report(level, path, msg):
    global problems
    if level == "RISK":
        problems += 1
    print(f"{level:5} {path}: {msg}")


def check_private(path, want_max):
    try:
        st = os.stat(path)
    except OSError as e:
        report("RISK", path, f"cannot stat ({e.strerror})")
        return
    m = stat.S_IMODE(st.st_mode)
    if st.st_uid != os.getuid():
        report("RISK", path, f"owned by uid {st.st_uid}, not you")
    if m & ~want_max:
        report("RISK", path, f"mode {m:o}, want {want_max:o} or stricter (chmod {want_max:o} '{path}')")
    else:
        report("OK", path, f"mode {m:o}")


def is_git_ignored(path):
    d = os.path.dirname(path)
    try:
        r = subprocess.run(["git", "-C", d, "check-ignore", "-q", path],
                           capture_output=True, timeout=10)
    except (OSError, subprocess.TimeoutExpired):
        return None
    if r.returncode == 128:  # not a git repo
        return None
    return r.returncode == 0


def main():
    vault_dir = os.path.join(HOME, ".synus", "secrets")
    if os.path.isdir(vault_dir):
        check_private(vault_dir, 0o700)
        vf = os.path.join(vault_dir, "env.json")
        if os.path.exists(vf):
            check_private(vf, 0o600)
    else:
        print(f"INFO  {vault_dir}: not present")

    roots = sys.argv[1:] or [os.path.join(HOME, "synus", "projects"), os.path.join(HOME, ".ssh")]
    skip = {"node_modules", ".git", ".venv", "venv", "__pycache__", "dist", "build", ".next"}
    for root in roots:
        root = os.path.expanduser(root)
        if not os.path.exists(root):
            continue
        for dirpath, dirnames, filenames in os.walk(root):
            dirnames[:] = [d for d in dirnames if d not in skip]
            for fn in filenames:
                p = os.path.join(dirpath, fn)
                if os.path.islink(p):
                    continue
                is_env = fn == ".env" or (fn.startswith(".env.") and fn not in (".env.example", ".env.sample", ".env.template"))
                is_key = fn.startswith("id_") and not fn.endswith(".pub") or fn.endswith((".pem", ".key", ".p12"))
                if is_env or is_key:
                    check_private(p, 0o600)
                if is_env:
                    ign = is_git_ignored(p)
                    if ign is False:
                        report("RISK", p, "not ignored by git (add to .gitignore)")
    print(f"\n{problems} problem(s) found")
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
