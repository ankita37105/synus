#!/usr/bin/env python3
"""Run one command with S3 credentials from the Synus vault injected into its environment.

Vault entry (~/.synus/secrets/env.json): username = access key ID, password = secret key,
site_url = S3 endpoint (e.g. https://<account>.r2.cloudflarestorage.com). Optional
extra fields: region, provider (rclone provider name). Secrets are never printed.

Sets for the child process:
  AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_DEFAULT_REGION, S3_REGION, and S3_ENDPOINT/AWS_ENDPOINT_URL
  when an endpoint is set  (boto3/awscli/restic)
  RCLONE_CONFIG_STORE_*  (rclone remote named "store")

  s3run.py r2-assets -- rclone lsd store:
  s3run.py b2-backups --provider Other --region us-west-004 -- restic -r s3:https://s3.us-west-004.backblazeb2.com/my-bucket snapshots
  s3run.py r2-assets -- python3 upload.py
"""
import argparse
import json
import os
import sys


def main():
    ap = argparse.ArgumentParser(usage="s3run.py LABEL [--provider P] [--region R] -- CMD ...")
    ap.add_argument("label")
    ap.add_argument("--provider", help="rclone s3 provider (Cloudflare, AWS, Wasabi, Minio, Other)")
    ap.add_argument("--region")
    argv = sys.argv[1:]
    if "--" not in argv:
        if any(x in ("-h", "--help") for x in argv):
            ap.print_help()
            return
        sys.exit("no command given (use: s3run.py LABEL [--provider P] [--region R] -- CMD ...)")
    i = argv.index("--")
    a = ap.parse_args(argv[:i])
    cmd = argv[i + 1:]
    if not cmd:
        sys.exit("no command given (use: s3run.py LABEL -- CMD ...)")

    path = os.path.expanduser("~/.synus/secrets/env.json")
    try:
        entries = json.load(open(path))
    except (OSError, ValueError) as e:
        sys.exit(f"cannot read vault {path}: {type(e).__name__}")
    e = next((x for x in entries if x.get("label") == a.label), None)
    if not e or not e.get("username") or not e.get("password"):
        sys.exit(f"vault label '{a.label}' missing or incomplete (add it in Synus Settings -> Env)")

    endpoint = e.get("site_url", "")
    if endpoint and not endpoint.startswith("http"):
        endpoint = "https://" + endpoint
    region = a.region or e.get("region") or ("auto" if "r2.cloudflarestorage.com" in endpoint else "us-east-1")
    provider = a.provider or e.get("provider") or (
        "Cloudflare" if "r2.cloudflarestorage.com" in endpoint else "AWS" if "amazonaws.com" in endpoint else "Other")

    env = dict(os.environ)
    env.update({
        "AWS_ACCESS_KEY_ID": e["username"],
        "AWS_SECRET_ACCESS_KEY": e["password"],
        "AWS_DEFAULT_REGION": region,
        "S3_REGION": region,
        "RCLONE_CONFIG_STORE_TYPE": "s3",
        "RCLONE_CONFIG_STORE_PROVIDER": provider,
        "RCLONE_CONFIG_STORE_ACCESS_KEY_ID": e["username"],
        "RCLONE_CONFIG_STORE_SECRET_ACCESS_KEY": e["password"],
        "RCLONE_CONFIG_STORE_REGION": region,
        "RCLONE_CONFIG_STORE_ENDPOINT": endpoint,
        "RCLONE_CONFIG_STORE_ACL": "private",
    })
    if endpoint:
        env["S3_ENDPOINT"] = endpoint
        env["AWS_ENDPOINT_URL"] = endpoint  # honored by recent boto3/awscli
    try:
        os.execvpe(cmd[0], cmd, env)
    except FileNotFoundError:
        sys.exit(f"command not found: {cmd[0]}")


if __name__ == "__main__":
    main()
