---
name: postgres-schema-design
description: "Design a normalized, constrained PostgreSQL schema from requirements, with indexes, DDL migration and seed data. Use for new data models."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [databases, postgres, postgresql, schema, ddl, data-modeling, indexes, constraints]
    related_skills: [migration-planning, sql-query-optimization, database-backup-and-restore, api-backend, fullstack-webapp]
---

# PostgreSQL schema design

Use when the user needs a new database model, wants to review or extend an existing schema, or an app (see `fullstack-webapp`, `api-backend`) needs its tables designed properly before code is written.

## 1. Inputs to ask for
- What the data describes: entities, a few real example records, and the 5-10 most important questions/queries the app will run.
- Expected scale (rows per table in a year, writes per second) and who writes (one app, many services, imports).
- Multi-tenant? (one DB per customer, `tenant_id` column, or schema per tenant).
- Existing database to extend? Get its connection as a vault label (SYNUS.md section 5), never a pasted password.
- Retention / privacy rules (personal data, deletion requests, audit needs).
Choose sensibly yourself for anything else (naming, key types, timestamps) and state the choice.

## 2. Setup (local Postgres on Ubuntu 24.04)
```bash
command -v psql pg_ctl docker
# Preferred rootless option if Docker is usable by synus:
docker run -d --name <slug>-pg -e POSTGRES_PASSWORD_FILE=/run/secrets/pgpw \
  -v ~/synus/projects/<slug>/.pgpw:/run/secrets/pgpw:ro -v <slug>-pgdata:/var/lib/postgresql/data \
  -p 127.0.0.1:5433:5432 postgres:16
# Or system package (needs sudo; ask first): sudo apt install postgresql-16 postgresql-client-16
```
Generate the password into a 0600 file (`umask 077; openssl rand -base64 24 > .pgpw`), add `.pgpw` to `.gitignore`, and connect via `~/.pgpass` (mode 0600, `host:port:db:user:password`) so the password never appears in argv. Bind to 127.0.0.1 only.

## 3. Procedure
1. Write `~/synus/projects/<slug>/db/MODEL.md`: entities, attributes, relationships (1:1, 1:N, M:N), cardinality, and the key queries. Optionally a Mermaid `erDiagram`.
2. Normalize to 3NF by default; denormalize only for a measured read path and document it. M:N becomes a join table with a composite primary key.
3. Keys: `id bigint generated always as identity primary key` (or `uuid` with `gen_random_uuid()` when IDs are exposed publicly or generated client-side; Postgres 16 has it built in). Natural uniqueness as `UNIQUE` constraints, not as the PK.
4. Types: `text` (not varchar(n) unless a real limit), `timestamptz` (never `timestamp` for events), `numeric(12,2)` for money (never float), `boolean`, `jsonb` only for genuinely schemaless parts, `citext` (extension) for case-insensitive emails. Enums: a lookup table or `CHECK (status IN (...))`; native `ENUM` types are hard to change.
5. Constraints are the schema's job: `NOT NULL` by default, `CHECK` for ranges, `FOREIGN KEY ... ON DELETE` chosen deliberately (`RESTRICT` default, `CASCADE` only for owned children), `UNIQUE` incl. partial (`WHERE deleted_at IS NULL`). Exclusion constraints (`btree_gist`) for non-overlapping ranges.
6. Standard columns: `created_at timestamptz not null default now()`, `updated_at` maintained by a trigger or the app. Soft delete only if the product needs undo/audit.
7. Indexes: every FK column used in joins, columns in frequent `WHERE`/`ORDER BY`, composite in query order (equality first, then range). Partial indexes for hot subsets, GIN for `jsonb`/full text (`tsvector`), `pg_trgm` for `ILIKE '%x%'`. Do not index everything; each index costs writes.
8. Multi-tenant: `tenant_id` on every tenant table, in composite PKs/indexes, and consider Row-Level Security (`ALTER TABLE ... ENABLE ROW LEVEL SECURITY` + policies).
9. Roles: an owner role for migrations and a least-privilege app role (`GRANT SELECT, INSERT, UPDATE, DELETE`), no superuser for the app.
10. Write DDL as the first migration (`db/migrations/0001_init.sql`, or the project's tool: Alembic, Prisma, Drizzle, sqitch, dbmate; see `migration-planning`). Wrap in `BEGIN; ... COMMIT;`.
11. Seed realistic data (`db/seed.sql` or a Python script with `psycopg` / `Faker`) at roughly the expected volume for one table, then run the key queries with `EXPLAIN (ANALYZE, BUFFERS)` (see `sql-query-optimization`).
12. Lint: `uvx --from squawk-cli squawk db/migrations/*.sql` (free migration linter) if available; otherwise review against the pitfalls below.

```bash
psql "host=127.0.0.1 port=5433 dbname=<db> user=<owner>" -v ON_ERROR_STOP=1 -f db/migrations/0001_init.sql
psql ... -c '\d+ <table>'
```

## 4. Definition of done
- MODEL.md, migration file(s) and seed in the project repo; migration applies cleanly to an empty DB and the app role can do exactly what it needs.
- Every key query from step 1 runs and uses an index where it should (EXPLAIN output saved in `db/explain/`).
- Constraints reject bad data: a short test inserting invalid rows proves NOT NULL / CHECK / FK / UNIQUE fire.
- Decisions (key type, denormalizations, tenancy) recorded in NOTES.md.

## 5. Pitfalls
- `timestamp` without zone, floats for money, `serial` in new code (use identity), storing comma lists instead of a join table.
- Missing index on FK columns makes deletes on the parent slow and lock-heavy.
- Over-using `jsonb` hides structure and loses constraints.
- Reserved words as names (`user`, `order`); use plural snake_case (`users`, `orders`).
- Case-sensitive unique emails; use `citext` or a unique index on `lower(email)`.
- UUIDv4 PKs on huge, insert-heavy tables bloat indexes; prefer bigint identity or time-ordered UUIDs.

## 6. Safety
- Database passwords live in the vault or a 0600 file; never print them, put them in argv/URLs, commit them, or write them to NOTES.md. Use `~/.pgpass` or `PGPASSFILE`.
- Never expose Postgres to the internet (bind 127.0.0.1; no firewall change without asking).
- Working on an existing/production DB: read-only inspection is fine; ask before any DDL, and take a backup first (`database-backup-and-restore`).
- Personal data: collect only what is needed, mark PII columns in MODEL.md, and respect applicable privacy law (GDPR etc.). This is engineering guidance, not legal advice.
