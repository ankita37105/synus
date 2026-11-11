---
name: s3-compatible-storage-setup
description: "Set up S3-compatible object storage (R2, B2, Wasabi, AWS S3 or self-hosted Garage/MinIO) with scoped keys, rclone and boto3."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [s3, object-storage, r2, backblaze, minio, garage, rclone, boto3, restic, backups]
    related_skills: [backups, cost-monitoring-checklist, static-site-hosting, docker-compose-app, secrets-hygiene-audit]
---

# S3-compatible storage setup

Use when the user wants object storage for an app (uploads, media), off-server backups, or a bucket for static files, using any S3-compatible provider or a self-hosted server on the VPS.

## 1. Ask for (once)
- Purpose (app uploads, backups, public assets), expected size and monthly traffic: this decides provider and cost.
- Provider already used, or let you suggest one. Cheap starting points (check current pricing pages; they change):
  - Cloudflare R2: small free tier, no egress fees. Good for public assets and app files.
  - Backblaze B2: small free tier, cheap storage, limited free egress. Good for backups.
  - AWS S3 / Wasabi / others: when the user already pays for them.
  - Self-hosted on this VPS: Garage (lightweight) or MinIO, only if disk space suffices and the data need not survive the VPS dying (never as the backup of this same VPS).
- A vault label holding the access key pair: `username` = access key ID, `password` = secret key, `site_url` = endpoint (optional extra fields `region`, `provider`). If missing, ask the user to create a bucket-scoped key in the provider console and save it in Synus Settings -> Env.
- Public or private bucket. Default private.

## 2. Tools (free, user-level)
```bash
mkdir -p ~/.local/bin
command -v rclone || (cd /tmp && curl -fsSLO https://downloads.rclone.org/rclone-current-linux-amd64.zip \
  && python3 -m zipfile -e rclone-current-linux-amd64.zip . && install -m 755 rclone-*-linux-amd64/rclone ~/.local/bin/) && rclone version | head -1
P=~/synus/projects/<slug>; cd $P && uv add boto3        # or: python3 -m pip install --user boto3
```
(arm64: `rclone-current-linux-arm64.zip`; `unzip` is often missing on Ubuntu 24.04, `python3 -m zipfile` is not.) Ubuntu 24.04 also has apt `rclone` and `restic` (older versions; ask before `sudo apt`). restic static binaries are on its GitHub releases page.

## 3. Credentials without plaintext config files
`scripts/s3run.py` reads the vault entry and runs ONE command with the credentials only in that process's environment (rclone remote named `store`, plus `AWS_*` / `S3_ENDPOINT` / `S3_REGION` for boto3, awscli and restic). Nothing is printed, nothing lands in argv or `rclone.conf`:
```bash
R="python3 <skill_dir>/scripts/s3run.py"
$R r2-assets -- rclone lsd store:
$R r2-assets -- rclone copy ./public store:my-bucket/assets --dry-run
```
Provider is guessed from the endpoint (R2 -> `Cloudflare`, region `auto`); override with `--provider AWS|Wasabi|Minio|Other --region <r>`. B2 S3 endpoint: `https://s3.<region>.backblazeb2.com`.

In app code, never hardcode keys; the service unit loads them from an `EnvironmentFile` (mode 600, outside the repo, generated from the vault):
```python
import os, boto3
from botocore.config import Config
s3 = boto3.client("s3", endpoint_url=os.environ.get("S3_ENDPOINT") or None, region_name=os.environ.get("S3_REGION", "auto"),
                  config=Config(s3={"addressing_style": "path"}))
s3.upload_file("report.pdf", "my-bucket", "reports/report.pdf", ExtraArgs={"ContentType": "application/pdf"})
url = s3.generate_presigned_url("get_object", Params={"Bucket": "my-bucket", "Key": "reports/report.pdf"}, ExpiresIn=3600)
```
Prefer presigned URLs over public buckets for user files.

## 4. Steps
1. Create the bucket (console, or `$R <label> -- rclone mkdir store:<bucket>` if the key may create buckets). Name it `<slug>-<purpose>`; AWS bucket names are global.
2. Scope the key to that bucket only (R2: Object Read & Write on one bucket; B2: application key restricted to the bucket; AWS: IAM policy on `arn:aws:s3:::<bucket>` and `arn:aws:s3:::<bucket>/*`).
3. Smoke test:
   ```bash
   echo ok > /tmp/synus-s3-test.txt
   $R <label> -- rclone copy /tmp/synus-s3-test.txt store:<bucket>/_synus_test/
   $R <label> -- rclone cat store:<bucket>/_synus_test/synus-s3-test.txt
   $R <label> -- rclone delete store:<bucket>/_synus_test/
   ```
4. Lifecycle: expire temp prefixes and old backup versions (provider console, or `aws s3api put-bucket-lifecycle-configuration` if awscli is installed) so storage does not grow forever.
5. CORS only if a browser uploads directly; allow the app's origin, never `*` with credentials.
6. Backups: prefer restic (encrypted, deduplicated). The repo password is a separate vault label, passed as `RESTIC_PASSWORD` via env in a script, never argv. `restic -r s3:<endpoint>/<bucket>/<host> init`, then `backup ~/synus/backups`, `forget --keep-daily 7 --keep-weekly 4 --keep-monthly 6 --prune`, and schedule it (`scheduled-job-design`). Test a restore to a temp dir.
7. Self-hosted (only if asked): Garage or MinIO via `docker compose` bound to `127.0.0.1`, data under `~/synus/`, behind Caddy with TLS. Generate root credentials into the service env file and tell the user to save them in the vault. Never expose the admin console publicly.
8. Record in NOTES.md: provider, endpoint, bucket(s), region, vault label, public/private, lifecycle rules. No secrets.

## Definition of done
- Upload, list, download and delete of a test object succeed with the scoped key; access to another bucket is denied.
- Private bucket: anonymous `curl -sI <public-or-endpoint-url>/<key>` returns 403/404. Public assets (if intended) return 200 with correct `Content-Type`.
- Backups (if in scope): one restore tested and timed.
- Expected monthly cost estimated from size and traffic and told to the user.

## Pitfalls
- Path-style vs virtual-host addressing: R2 and MinIO often need path style.
- `rclone sync` deletes destination files missing from the source: `--dry-run` first, and never swap source and destination.
- Egress, per-request (class A/B) and minimum-retention fees (Wasabi, Glacier tiers) can dwarf storage cost.
- Wrong `Content-Type` makes browsers download HTML/CSS; set it on upload.
- Clock skew breaks request signatures: check `timedatectl`.
- Losing the restic password means losing the backup; make sure the user has it saved in the vault.

## Safety
- Keys by vault label only; never print, commit, or put them in URLs or argv. Least-privilege, bucket-scoped keys.
- Ask first before making a bucket public, deleting buckets or objects you did not create, or choosing a paid tier.
- Do not publish other people's personal data or content the user has no rights to.
