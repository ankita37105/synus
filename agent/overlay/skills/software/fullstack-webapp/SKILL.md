---
name: fullstack-webapp
description: "Build, test and run a full-stack web app (frontend + API + DB) in a project directory."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [web, fullstack, nextjs, react, node, python, sqlite, postgres]
    related_skills: [api-backend, testing, vps-deploy-caddy, docker-compose-app]
---

# Full-stack web app

Use when the user wants a working website or web app, not just a mockup.

## 1. Pin the spec (5 minutes, then stop asking)
Write `~/synus/projects/<slug>/README.md` with: purpose, 3-7 user stories, pages/routes, data entities, auth needed (y/n), deploy target. Ask the user only about things you cannot choose sensibly (brand, payment provider, who logs in).

## 2. Default stack (change only with a reason)
- Small/medium app, one deploy unit: Next.js (App Router) + TypeScript + SQLite (better-sqlite3 or Drizzle) or Postgres if multi-user write load.
- Python-leaning or data-heavy: FastAPI + Jinja/HTMX or a Vite React frontend + SQLite/Postgres.
- Static content only: Astro or plain HTML/CSS; no backend.
- Styling: Tailwind or plain CSS. No heavy UI kits unless asked.

## 3. Build order
1. Scaffold: `npx create-next-app@latest <slug> --ts --app --eslint --no-src-dir --use-npm` (or `uv init` + `uv add fastapi uvicorn`). `git init`, first commit.
2. Data layer + migrations first; seed script with realistic data.
3. API/route handlers with input validation (zod / pydantic). Return proper status codes.
4. Pages: vertical slices (one user story end to end), not all layouts first.
5. Auth if needed: use a vetted library (Auth.js, or session cookies via `itsdangerous`/`passlib`). Hash with argon2/bcrypt. Never roll your own crypto. Cookies `HttpOnly; Secure; SameSite=Lax`.
6. Config via env vars; ship `.env.example`, never commit `.env`.
7. Error/empty/loading states on every page. Mobile layout checked at 375px.

## 4. Quality bar (all must hold before saying done)
- `npm run build` / `pytest` passes; lint clean; no TypeScript errors.
- App starts from a clean clone using only the README steps (test it: fresh clone to temp dir).
- Core flow verified with a real request or Playwright (see `testing`), not just "it compiles".
- No secrets in the repo (`git grep -nEi "(api[_-]?key|secret|password)\s*="`).
- Basic security: validated inputs, parameterized queries, rate limit on login, CORS not `*` for credentialed routes, security headers.
- Lighthouse-ish sanity: images sized, no console errors.

## 5. Run and hand over
- Dev check: run in background with log, `curl -s localhost:<port>/ | head`.
- Production: use `vps-deploy-caddy` or `docker-compose-app`.
- Final summary: URL, repo path, how to run, stack, what is not done.
