# Synus API

The API contract is in **[SYNUS-API.md](SYNUS-API.md)**. That file is the single source of truth for the hub, the web app, and synus-link. If another file disagrees with it, SYNUS-API.md wins.

This page only covers two things: the basic rules, and how to run the hub to try the API.

## Basic rules

- Base URL: your hub, for example `https://synus.example.com`. Locally: `http://localhost:8642`.
- Bodies are JSON, UTF-8.
- Errors look like `{"error":{"code":"snake_case","message":"human text"}}`.
- Log in with `Authorization: Bearer <session token>`. The browser can also use the `synus_session` cookie. Cookie-based writes must send `Content-Type: application/json`.
- Public endpoints (no login): `GET /api/health`, `POST /api/register`, `POST /api/login`, `GET /install.sh`, and the node endpoints, which use join or node tokens.

## Run the hub locally

From PowerShell, with `SYNUS_TOKEN_SECRET` set (see [ONBOARDING.md](ONBOARDING.md) section 4 for the full steps):

```powershell
cd engine-go
$env:CGO_ENABLED = "1"
go run -tags sqlite_fts5 ./cmd/synus-hub
```

Check that it is up:

```sh
curl http://localhost:8642/api/health
```

```json
{ "ok": true, "version": "dev" }
```

Create an account. `name` is optional and defaults to the part of the email before the `@`:

```sh
curl -X POST http://localhost:8642/api/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"ada@example.com","password":"correct horse battery staple","name":"Ada"}'
```

The response has a `token` and the `user`. Save the token, then call a protected endpoint:

```sh
curl http://localhost:8642/api/me -H "Authorization: Bearer $TOKEN"
```

For the full list of endpoints, request and response shapes, and the live sync protocol, see [SYNUS-API.md](SYNUS-API.md).
