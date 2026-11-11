#!/usr/bin/env python3
"""PostgreSQL backup with checksum, retention and optional restore test.

Credentials are never taken on the command line: libpq reads them from
~/.pgpass (mode 0600), PGPASSFILE, or PGPASSWORD set in the environment
by the caller (for example via `synus-secrets run <label> -- ...`).

Examples:
  pg_backup.py backup --dsn "host=127.0.0.1 port=5432 dbname=app user=app_backup" \
      --out ~/synus/backups/app --keep 14
  pg_backup.py verify ~/synus/backups/app/app-20261111T020000Z.dump
  pg_backup.py restore-test ~/synus/backups/app/app-20261111T020000Z.dump \
      --dsn "host=127.0.0.1 port=5433 dbname=postgres user=postgres" --check-table public.users
"""
import argparse
import datetime as dt
import hashlib
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path


def die(msg, code=1):
    print(f"error: {msg}", file=sys.stderr)
    sys.exit(code)


def need(tool):
    if not shutil.which(tool):
        die(f"{tool} not found (apt: postgresql-client-16, or use the server's docker image)")


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def dsn_dbname(dsn):
    m = re.search(r"dbname=(\S+)", dsn)
    return m.group(1) if m else "db"


def check_dsn(dsn):
    if re.search(r"password\s*=", dsn, re.I) or re.search(r"://[^/@:]+:[^/@]+@", dsn):
        die("DSN contains a password; use ~/.pgpass or PGPASSWORD in the environment instead")


def run(cmd, **kw):
    # Command lines here never contain secrets (checked by check_dsn).
    return subprocess.run(cmd, check=False, **kw)


def cmd_backup(a):
    need("pg_dump")
    check_dsn(a.dsn)
    out = Path(os.path.expanduser(a.out))
    out.mkdir(parents=True, exist_ok=True)
    os.chmod(out, 0o700)
    name = a.name or dsn_dbname(a.dsn)
    stamp = dt.datetime.now(dt.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    final = out / f"{name}-{stamp}.dump"
    tmp = final.with_suffix(".dump.partial")
    old_umask = os.umask(0o077)
    try:
        cmd = ["pg_dump", "--format=custom", "--compress=6", "--no-password", f"--file={tmp}", a.dsn]
        for t in a.exclude_table_data or []:
            cmd.insert(1, f"--exclude-table-data={t}")
        r = run(cmd, stderr=subprocess.PIPE, text=True)
        if r.returncode != 0:
            tmp.unlink(missing_ok=True)
            die(f"pg_dump failed: {r.stderr.strip()[:500]}")
        if tmp.stat().st_size == 0:
            tmp.unlink(missing_ok=True)
            die("pg_dump produced an empty file")
        tmp.rename(final)
        digest = sha256(final)
        (final.parent / (final.name + ".sha256")).write_text(f"{digest}  {final.name}\n")
    finally:
        os.umask(old_umask)
    print(f"backup: {final} ({final.stat().st_size} bytes) sha256={digest[:16]}...")
    if not verify_file(final):
        die("verification of the new dump failed")
    prune(out, name, a.keep)


def verify_file(path):
    need("pg_restore")
    path = Path(path)
    side = path.parent / (path.name + ".sha256")
    if side.exists():
        expected = side.read_text().split()[0]
        if sha256(path) != expected:
            print(f"verify: CHECKSUM MISMATCH {path}", file=sys.stderr)
            return False
    r = run(["pg_restore", "--list", str(path)], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    if r.returncode != 0:
        print(f"verify: pg_restore --list failed: {r.stderr.strip()[:300]}", file=sys.stderr)
        return False
    entries = [l for l in r.stdout.splitlines() if l and not l.startswith(";")]
    tables = sum(1 for l in entries if " TABLE DATA " in l)
    print(f"verify: ok, {len(entries)} TOC entries, {tables} tables with data")
    return True


def prune(out, name, keep):
    if keep <= 0:
        return
    # Match only this prefix's timestamped dumps (not e.g. "<name>-staging-...").
    pat = re.compile(re.escape(name) + r"-\d{8}T\d{6}Z\.dump")
    dumps = sorted(p for p in out.glob(f"{name}-*.dump") if pat.fullmatch(p.name))
    for old in dumps[:-keep]:
        old.unlink()
        (old.parent / (old.name + ".sha256")).unlink(missing_ok=True)
        print(f"pruned: {old.name}")


def cmd_verify(a):
    sys.exit(0 if verify_file(a.dump) else 1)


def cmd_restore_test(a):
    need("pg_restore")
    need("psql")
    check_dsn(a.dsn)
    if "://" in a.dsn:
        die("restore-test needs a keyword DSN (host=... port=... dbname=... user=...), not a URI")
    if not verify_file(a.dump):
        die("dump failed verification")
    scratch = a.scratch_db or "synus_restore_test_" + dt.datetime.now().strftime("%Y%m%d%H%M%S")
    if not re.fullmatch(r"[a-z_][a-z0-9_]{0,62}", scratch) or "restore_test" not in scratch:
        die("scratch db name must be lowercase and contain 'restore_test' (safety guard)")
    base = ["psql", "--no-password", "-v", "ON_ERROR_STOP=1", "-qAt", a.dsn]
    r = run(base + ["-c", f"CREATE DATABASE {scratch}"], stderr=subprocess.PIPE, text=True)
    if r.returncode != 0:
        die(f"cannot create scratch db: {r.stderr.strip()[:300]}")
    scratch_dsn = re.sub(r"dbname=\S+", f"dbname={scratch}", a.dsn) if "dbname=" in a.dsn else a.dsn + f" dbname={scratch}"
    ok = False
    try:
        r = run(["pg_restore", "--no-password", "--no-owner", "--no-privileges", "--exit-on-error",
                 f"--jobs={a.jobs}", f"--dbname={scratch_dsn}", str(a.dump)],
                stderr=subprocess.PIPE, text=True)
        if r.returncode != 0:
            die(f"restore failed: {r.stderr.strip()[:500]}")
        q = ("SELECT count(*) FROM information_schema.tables "
             "WHERE table_schema NOT IN ('pg_catalog','information_schema')")
        r = run(["psql", "--no-password", "-qAt", scratch_dsn, "-c", q], stdout=subprocess.PIPE, text=True)
        print(f"restore-test: {r.stdout.strip()} tables restored into {scratch}")
        for t in a.check_table or []:
            if not re.fullmatch(r"[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)?", t):
                die(f"bad table name {t}")
            r = run(["psql", "--no-password", "-qAt", scratch_dsn, "-c", f"SELECT count(*) FROM {t}"],
                    stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            if r.returncode != 0:
                die(f"check {t} failed: {r.stderr.strip()[:200]}")
            print(f"restore-test: {t} rows={r.stdout.strip()}")
        ok = True
    finally:
        if not a.keep_scratch:
            run(base + ["-c", f"DROP DATABASE IF EXISTS {scratch}"])
            print(f"restore-test: dropped scratch db {scratch}")
    print("restore-test: PASSED" if ok else "restore-test: FAILED")


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = p.add_subparsers(dest="cmd", required=True)
    b = sub.add_parser("backup", help="pg_dump -Fc + sha256 + verify + retention")
    b.add_argument("--dsn", required=True, help="libpq keyword DSN without password")
    b.add_argument("--out", required=True, help="backup directory (created 0700)")
    b.add_argument("--name", help="file prefix (default: dbname)")
    b.add_argument("--keep", type=int, default=14, help="number of dumps to keep (0 = keep all)")
    b.add_argument("--exclude-table-data", action="append", help="table pattern to dump schema-only")
    b.set_defaults(func=cmd_backup)
    v = sub.add_parser("verify", help="check checksum and that the archive is readable")
    v.add_argument("dump")
    v.set_defaults(func=cmd_verify)
    t = sub.add_parser("restore-test", help="restore into a throwaway database and count rows")
    t.add_argument("dump")
    t.add_argument("--dsn", required=True, help="DSN of a server where a scratch db may be created")
    t.add_argument("--scratch-db", help="name, must contain 'restore_test'")
    t.add_argument("--check-table", action="append", help="schema.table to count rows in")
    t.add_argument("--jobs", type=int, default=2)
    t.add_argument("--keep-scratch", action="store_true")
    t.set_defaults(func=cmd_restore_test)
    a = p.parse_args()
    a.func(a)


if __name__ == "__main__":
    main()
