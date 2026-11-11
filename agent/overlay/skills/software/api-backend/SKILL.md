---
name: api-backend
description: "Design and build a REST/JSON API backend (FastAPI or Express) with validation, auth, migrations, tests and docs."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [api, backend, fastapi, express, rest, postgres, sqlite]
    related_skills: [fullstack-webapp, testing, docker-compose-app]
---

# API backend

## Design first
- List resources and operations in `API.md` (method, path, auth, request, response, errors). Nouns in paths, plural (`/v1/orders/{id}`), version prefix `/v1`.
- Status codes: 200/201/204 ok, 400 bad input, 401 unauthenticated, 403 forbidden, 404 missing, 409 conflict, 422 validation, 429 rate limit, 5xx server. Error body: `{"error": {"code": "...", "message": "..."}}`.
- Pagination on every list endpoint (`limit`, `cursor`), idempotency keys on payment-like POSTs.

## Build (FastAPI default)
```bash
uv init <slug> && cd <slug> && uv add fastapi "uvicorn[standard]" sqlalchemy alembic pydantic-settings
uv add --dev pytest httpx ruff
```
- `app/main.py` (routes), `app/models.py`, `app/schemas.py` (pydantic), `app/db.py`, `app/settings.py` (env only), `alembic/` migrations (never edit the DB by hand).
- Validation with pydantic at the edge; parameterized queries only (SQLAlchemy ORM/Core).
- Auth: API keys (hash at rest, show once) or JWT with short expiry + refresh; passwords argon2. Authorization check per object, not just per route.
- Rate limiting (`slowapi`) and request size limits; CORS allow-list.
- Health endpoint `GET /healthz` (no auth, checks DB). Structured JSON logs; no secrets or full tokens in logs.
- Express alternative: `express`, `zod`, `helmet`, `pino`, `drizzle-orm`/`prisma`.

## Verify
- Tests with `httpx.AsyncClient`/`TestClient` against a temp DB: happy path, validation error, unauthorized, forbidden (user A cannot read user B's object), not found.
- OpenAPI served at `/docs`; export `openapi.json` into the repo.
- Smoke with curl and show real responses in the summary.
- Load sanity: `hey -n 500 -c 20 http://127.0.0.1:<port>/healthz` (if installed).

## Run
`uvicorn app.main:app --host 127.0.0.1 --port <port>` under systemd --user or docker; reverse proxy via `vps-deploy-caddy`.
