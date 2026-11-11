---
name: docker-compose-app
description: "Containerize an app and run it with docker compose (app + database + proxy), with healthchecks, volumes and safe defaults."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [docker, compose, containers, deploy, postgres]
    related_skills: [vps-deploy-caddy, backups, monitoring]
---

# Docker Compose app

## Preflight
`docker --version && docker compose version && docker ps >/dev/null && echo usable`. If the user is not in the `docker` group, do not use sudo docker silently: tell the user, or fall back to `vps-deploy-caddy`. Note rootless docker as an option.

## Dockerfile rules
- Pin base image tags (`node:22-alpine`, `python:3.12-slim`), multi-stage builds, copy lockfiles first for cache, run as non-root (`USER node` / `USER app`), `.dockerignore` (node_modules, .git, .env).
- One process per container; app listens on `0.0.0.0` inside the container.

## compose.yaml skeleton
```yaml
services:
  app:
    build: .
    restart: unless-stopped
    env_file: .env
    ports: ["127.0.0.1:3100:3000"]      # loopback only; Caddy fronts it
    depends_on:
      db: { condition: service_healthy }
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:3000/healthz"]
      interval: 30s
      timeout: 5s
      retries: 3
  db:
    image: postgres:16-alpine
    restart: unless-stopped
    environment:
      POSTGRES_PASSWORD_FILE: /run/secrets/db_password
      POSTGRES_DB: app
    secrets: [db_password]
    volumes: [dbdata:/var/lib/postgresql/data]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres"]
      interval: 10s
      retries: 5
volumes: { dbdata: {} }
secrets:
  db_password: { file: ./secrets/db_password }   # chmod 600, not in git
```
Never publish the database port. Use named volumes for data.

## Operate
```bash
docker compose config -q                 # validate
docker compose up -d --build
docker compose ps ; docker compose logs -f --tail 100 app
docker compose exec db pg_dump -U postgres app | gzip > ~/synus/backups/<slug>-$(date +%F).sql.gz
docker compose pull && docker compose up -d      # update
docker image prune -f                    # safe cleanup (ask before `system prune -a --volumes`)
```
Reboot survival: `restart: unless-stopped` plus docker enabled at boot.

## Quality bar
Healthy status for all services, app reachable via proxy URL, data survives `docker compose down && up -d`, backup command tested, `.env` and secrets not in git, resource limits (`mem_limit`) on small VPSes.
