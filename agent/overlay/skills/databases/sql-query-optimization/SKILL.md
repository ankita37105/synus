---
name: sql-query-optimization
description: "Find and fix slow SQL in PostgreSQL (or SQLite/MySQL) with EXPLAIN ANALYZE, pg_stat_statements, indexes and query rewrites."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [databases, sql, postgres, performance, explain, indexes, pg_stat_statements, tuning]
    related_skills: [postgres-schema-design, migration-planning, database-backup-and-restore, debugging, monitoring]
---

# SQL query optimization

Use when a page/API/report is slow and the database is suspected, when the user hands you a slow query, or for a periodic "what is our DB spending time on" review.

## 1. Inputs to ask for
- The slow query text (or the endpoint/job) and how slow is "slow" (current vs target latency).
- Database engine and version (`SELECT version();`), and whether this is production or a copy.
- Connection as a vault label (SYNUS.md section 5). Prefer a read-only role or a restored copy for experiments.
- Permission to create indexes / change settings on the real DB (default: ask first).

## 2. Setup
```bash
command -v psql || echo "client missing: sudo apt install postgresql-client-16 (ask first), or: docker run --rm -it postgres:16 psql ..."
export PGPASSFILE=~/.pgpass   # mode 0600; never pass the password on the command line
psql "host=<h> dbname=<db> user=<ro_user>" -c 'select version();'
```
Optional free tools: `pgbadger` (apt) for log analysis, `uvx pgcli` for an interactive client. Online plan visualisers receive the plan text; plans can contain data values, so only upload with the user's consent and after redaction.

## 3. Procedure
1. Find the heavy hitters, do not guess. If `pg_stat_statements` is enabled:
   ```sql
   SELECT calls, round(total_exec_time) AS total_ms, round(mean_exec_time::numeric, 1) AS mean_ms, rows,
          left(query, 120) AS q
   FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT 15;
   ```
   Enabling it needs `shared_preload_libraries` plus a restart: ask first. Alternative: `log_min_duration_statement = 500` and `pgbadger` on the log.
2. Reproduce one query with real parameters and measure:
   `EXPLAIN (ANALYZE, BUFFERS, VERBOSE, SETTINGS) <query>;` Save to `~/synus/projects/<slug>/db/explain/<name>-before.txt`.
   For INSERT/UPDATE/DELETE wrap in `BEGIN; EXPLAIN ANALYZE ...; ROLLBACK;` because ANALYZE really executes the statement.
3. Read the plan bottom-up: the node with the biggest actual time; estimated vs actual rows (off by 10x+ means stale stats or correlated columns); `Seq Scan` on a large table with a selective filter; large `Rows Removed by Filter`; nested loops over many rows; sorts/hashes spilling to disk (`external merge`, `Batches: >1`); high `shared read` buffers.
4. Fix in this order (cheapest and safest first):
   - Stats: `ANALYZE <table>;` extended statistics for correlated columns (`CREATE STATISTICS s1 (dependencies) ON a, b FROM t;`).
   - Query shape: select only needed columns; make predicates sargable (no function wrapped around an indexed column, or index the expression: `ON t (lower(email))`); replace `OFFSET` pagination with keyset (`WHERE (created_at, id) < ($1, $2) ORDER BY created_at DESC, id DESC LIMIT 50`); `EXISTS` instead of `IN (subquery)` or `DISTINCT` over joins; split `OR` across different columns into `UNION ALL`; kill N+1 patterns in the app (batch with `WHERE id = ANY($1)`).
   - Indexes: composite with equality columns first, then range, then order-by; covering (`INCLUDE (...)`) for index-only scans; partial for hot subsets; `pg_trgm` GIN for `LIKE '%x%'`; GIN for `jsonb @>` and full-text search. On live tables use `CREATE INDEX CONCURRENTLY` (not inside a transaction).
   - Schema: a maintained counter column or a materialized view (`REFRESH MATERIALIZED VIEW CONCURRENTLY`, needs a unique index) for heavy aggregates.
   - Settings (server-wide, ask first): per-session `SET work_mem = '256MB'` for one report; `shared_buffers` ~25% of RAM, `effective_cache_size` ~50-75%, `random_page_cost = 1.1` on SSD. State the RAM you assumed.
5. Re-run EXPLAIN ANALYZE, save `-after.txt`, compare time and buffers. Run each 3 times to discount cache warm-up.
6. Check collateral cost: index size (`SELECT pg_size_pretty(pg_relation_size('<index>'));`), write overhead, and unused indexes (`pg_stat_user_indexes WHERE idx_scan = 0`; propose dropping only after the user confirms, and note stats reset on restart).
7. Put every schema change (index, statistics) into a migration file in the repo (see `migration-planning`), not only as an ad-hoc psql command.

Other engines: SQLite `EXPLAIN QUERY PLAN`, `ANALYZE`, `PRAGMA journal_mode=WAL`. MySQL/MariaDB `EXPLAIN ANALYZE` (8.0+), `performance_schema`, slow query log.

## 4. Definition of done
- Before/after plans and timings saved; target latency met, or the remaining bottleneck explained (app code, network, lock contention).
- Every change lives in a migration or app commit; nothing exists only as a manual command on the server.
- Report: the query, root cause in one sentence, fix, measured improvement (e.g. "820 ms -> 14 ms, median of 3 runs"), size of indexes added.

## 5. Pitfalls
- Testing on a tiny dev DB: the planner chooses differently at real volumes. Use a restored copy or realistic seed data.
- `EXPLAIN ANALYZE` on DML modifies data unless rolled back.
- Plain `CREATE INDEX` blocks writes for the whole build; use `CONCURRENTLY` on live tables and check for an `INVALID` index if it fails (`\d <table>`).
- Prepared statements and ORMs may use generic plans; test with the same parameter types.
- Lock waits look like slow queries: check `pg_stat_activity` (`wait_event_type = 'Lock'`) and `pg_locks` first.
- More indexes is not always better; each slows writes and uses memory.

## 6. Safety
- Never print connection strings with passwords or paste them into reports; refer to the vault label.
- Query plans and `pg_stat_statements` can contain real data (emails, names). Redact before reports or any upload.
- Ask before: creating/dropping indexes on production, changing server settings, restarts, `VACUUM FULL` or `REINDEX` without `CONCURRENTLY` (heavy locks), or killing sessions (`pg_terminate_backend`).
- Only analyse databases the user owns or is authorized to manage.
