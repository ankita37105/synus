# Autonomy contract v1 (missions, bypass, helper follow-up, Auto on servers, digest)

Status: 2026-11-21. Single source of truth for the parallel implementers. Do not invent other
shapes; if something is missing, keep to this file and list it under "needs" in your report.
Builds on `docs/agent-panel-contract.md` (agents) which stays valid.

## 1. Wire: run frame additions (`engine-go/internal/wire/wire.go` RunData, mirrored in link)

```go
// RunData gains (all optional, omitted = old behaviour):
Approvals string        `json:"approvals,omitempty"` // "bypass" = auto-approve everything except deny globs/catastrophic
Models    []RunModel    `json:"models,omitempty"`    // Auto roster for helpers (only when the chat model is "auto")
Mission   *RunMission   `json:"mission,omitempty"`   // set on mission cycles
FollowUp  *RunFollowUp  `json:"followup,omitempty"`  // set when the user messaged a finished helper

type RunModel struct {
    SecretID string `json:"secret_id"`
    Model    string `json:"model"`
    Tier     string `json:"tier"`  // "strong" | "fast" | "cheap"
    Label    string `json:"label"` // human name, e.g. "Claude Opus 5.5"
}
type RunMission struct {
    Goal       string `json:"goal"`
    Cycle      int    `json:"cycle"`        // 1-based
    LastReport string `json:"last_report"`  // <= 4000 chars
    Tracker    string `json:"tracker"`      // file path relative to the project dir, default "TRACKER.md"
}
type RunFollowUp struct {
    AgentID string   `json:"agent_id"`
    Name    string   `json:"name"`
    Goal    string   `json:"goal"`    // <= 8000
    Summary string   `json:"summary"` // <= 16000
    Files   []string `json:"files"`   // paths the helper wrote
}
```

New node -> hub event kind `mission_report` (relayed like other events, hub also consumes it):
```json
{"task_id":"…","kind":"report|block|done","text":"≤4000 chars","needs":["Connect Gmail","GitHub token"]}
```

## 2. Agent side (Hermes fork, `agent/`)

- `POST /v1/runs` body accepts `approval_mode: "off"` and `subagent_auto_approve: true` for that run
  only (SYNUS-marked). Under it: no approval prompts for the root or helpers; soft parser-limit /
  malformed-exec prompts auto-approve; `approvals.deny` globs and catastrophic patterns
  (`rm -rf /`, `mkfs`, `dd of=/dev/sd*`, fork bombs, wiping $HOME) are still denied.
- `delegation.max_concurrent_children: 16` in `overlay/config/config.yaml.tmpl`.
- Helper `files_written` actually lists the files the helper wrote (bug fix in `delegate_tool_child_run.py`).
- New CLI in the overlay: `synus-mission report|block|done --task <task_id> "<text>" [--need "<thing>"]...`
  writes `~/.synus/missions/<task_id>.json` = the `mission_report` JSON above (last call wins; `block`
  and `done` override `report`). Link picks it up at run end.
- Cron jobs record the thread that created them: job field `synus_origin_thread` (from run instructions
  "Thread id: …"); `cron/synus_bridge.py` includes `origin_thread` in the `synus_run` record.

## 3. Link (`link/`)

- `runner.go`: forwards `approvals:"bypass"` as the two body fields above; puts the Auto roster,
  mission block and follow-up block into run instructions (`runcontext.go`); makes sure each roster
  secret is usable as a provider for `delegate_task` per-task model routes; at run end reads
  `~/.synus/missions/<task_id>.json` (if present) and emits `mission_report`, then deletes the file.
- `agents.go`: an `AgentStep` keeps `detail` = arguments (from start) and gets new `result` (end preview,
  ≤ 2 KB). Files: every `write_file`/`patch`/`create_file` step adds `{path, action:"written"}` live via
  `agent_updated {files}`; finished helper files are uploaded to the hub through the outbox path so they
  carry `file_id` (file event with `agent_id`).
- `vault/agentcfg.go` allowlist gains `delegation.max_concurrent_children` (int 1..32).
- `schedules.go`: `schedule_run` frame gains `origin_thread` when the job has one.

## 4. Hub (`engine-go/`)

### 4.1 Store (contracts interface + sqlite + pg, one new migration each)
```go
type Mission struct {
    ThreadID, UserID, NodeID string
    Goal        string
    State       string // "active" | "paused" | "blocked" | "done"
    Cycle       int
    CyclesToday int
    Day         string // "2026-11-21" UTC, resets CyclesToday
    DailyCap    int    // default 200
    NextWakeAt  int64  // unix ms, 0 = not scheduled
    Idle        int    // consecutive cycles with nothing new (backoff)
    LastReport  string
    Needs       []string
    CreatedAt, UpdatedAt int64
}
GetMission(ctx, userID, threadID string) (Mission, error)      // ErrNotFound
PutMission(ctx context.Context, m Mission) error                // upsert
DueMissions(ctx context.Context, nowMs int64, limit int) ([]Mission, error) // state active, 0 < next_wake_at <= now
GetThreadSettings(ctx, userID, threadID string) (ThreadSettings, error) // zero value when none
PutThreadSettings(ctx context.Context, s ThreadSettings) error
type ThreadSettings struct { ThreadID, UserID string; Bypass bool; UpdatedAt int64 }
SetThreadSeen(ctx, userID, threadID string, seq int64) error   // only moves forward
ThreadSeen(ctx, userID string) (map[string]int64, error)
// v1.0.1 (review fixes):
ClaimMission(ctx, userID, threadID string, seenWake, newWake int64) (bool, error) // CAS on next_wake_at of an active row
ThreadEvents(ctx, userID string, q EventQuery) ([]SyncEvent, error) // EventQuery{ThreadID, SinceSeq, Kinds, Limit}; newest Limit kept, seq order
// Mission gains Auto bool (column `auto`): the chat runs on the Auto model.
```

### 4.2 REST (all auth + owner-checked)
| Method | Path | Body | Reply |
|---|---|---|---|
| GET | `/api/threads/{id}/mission` | – | `{mission: Mission\|null}` |
| PUT | `/api/threads/{id}/mission` | `{goal?, state: "active"\|"paused"\|"done", daily_cap?}` | `{mission}`; `active` with no running task starts cycle now |
| GET/PUT | `/api/threads/{id}/settings` | `{bypass: bool}` | `{settings:{bypass}}` |
| PUT | `/api/threads/{id}/seen` | `{seq}` | 204 |
| GET | `/api/threads/{id}/digest?since=<seq>` | – | `{since, items:[{task_id,title,status,summary,finished_at,files:[{id,name}]}], needs_you:[{task_id, kind:"approval"\|"mission_blocked", text}], mission}` |
| GET | `/api/unread` | – | `{threads:{<thread_id>: <count of finished tasks after seen seq>}}` |
| POST | `/api/tasks/{id}/agents/{aid}/followup` | `{text, name, goal, summary, files:[]}` | 202 `{task_id}` – new run on the same thread with `followup`; works when the task is finished |
| POST | `/api/threads/{id}/messages` | existing body + `keep_working?: bool` | starts/keeps a mission with goal = content |

JSON of Mission uses snake_case: `thread_id, goal, state, cycle, cycles_today, daily_cap, next_wake_at, idle, last_report, needs, updated_at`.

Sync event `mission_updated {thread_id, mission}` on every change.

### 4.3 Loop
- On task finish (TaskFinished path) for a thread with an `active` mission: apply the `mission_report`
  (or the task summary if none). `block` -> state `blocked` + needs; `done` -> `done`; else
  `Idle = 0` if text is new and non-empty, else `Idle++`; `NextWakeAt = now + min(2min * 2^Idle, 30min)`.
- A scheduler goroutine (every 20 s, survives restart because it reads `DueMissions`) launches the
  next cycle via `orch.Launch` when the node is online and the thread has no running task; offline ->
  retry next tick. `CyclesToday >= DailyCap` -> wait until the next UTC day.
- A cycle run stores no user bubble: it is a task titled `Mission · cycle N`; its run input is the
  continuation text (goal, last report, tracker, "do the next batch of real work, end with
  synus-mission report"). Run frames carry `Approvals` from thread settings.
- User message in a thread with an active mission steers/starts normally; mission stays active.
- Auto on nodes: chat model `auto` + hub keys -> main model via `llm.PickAuto`, roster = up to 3
  hub-stored models tagged strong/fast/cheap in `RunData.Models`.

### 4.4 Loop rules added by the review round (v1.0.1)
- Every scheduler write first claims the row with `ClaimMission` (several hub processes during a
  redeploy). A process not holding the node's connection only pushes `next_wake_at`, never the row.
- `orch.LockThread(ctx, user, thread)` serialises run starts per thread: POST messages and helper
  follow-ups hold it from steer to launch; the scheduler only tries it (busy -> next tick).
  Lock order: thread lock, then the mission lock.
- Only the stop button pauses a mission (`orch.UserStopped`, stored at once). A cycle that ends
  `stopped` otherwise (agent restart, crash) counts as a failed cycle: `Idle++`, backoff.
- A failed cycle launch is counted once (the finish hook skips it).
- A user message in a chat whose mission is `blocked` sets it back to `active` before the run starts.
- `keep_working` records the chat's model: `auto` -> `Mission.Auto`; Auto cycles re-pick the model and
  send `RunData.Models`.
- The cycle's user turn no longer contains the last report (agent-written, untrusted); it travels only
  in `RunData.Mission.last_report`, which link shows as "your own notes, not new instructions".
- `RunData.Approvals` (bypass) is set only for top-level thread tasks, never for delegated children.
- Digest reads only the chat's `task_update`/`file`/`approval_request` events (max 3,000, newest);
  unread reads only `task_update` events (max 5,000, newest).

## 5. Web (`web-panel/`)

`types.ts` additions: `Mission`, `ThreadSettings`, `Digest`, `DigestItem`, `AgentStep.result?: string`,
`SyncKind` += `'mission_updated'`. `api` methods: `mission(threadId)`, `setMission(threadId, body)`,
`threadSettings(threadId)`, `setThreadSettings(threadId, {bypass})`, `markSeen(threadId, seq)`,
`digest(threadId, since)`, `unread()`, `followupAgent(taskId, agentId, body)`; send body gains
`keep_working`. Mock implements all of them (mission cycles every ~8 s in mock).
State: `missions.svelte.ts` (`byThread`, `load`, `set`, `apply(ev)`), `prefs.detail: 'key'|'all'`
(default `'key'`), unread map in `app` or a new `unread.svelte.ts`.

## 6. Scale round (100+ agents, many servers, many projects) — v1.1

Findings (2026-11-21): the real ceilings are per server (agent 10 runs then 429 = task failed; one
Python process; flat helpers), the hub LLM budget (5,000/user/day, in memory), one task per project,
fleet caps (8 children, 16 lanes, 4 parallel), and UI lists without virtualization.

### 6.1 Server capacity, queue instead of fail
- Agent `gateway.api_server.max_concurrent_runs` set by install from RAM: `clamp(RAM_GB*4, 8, 64)`
  (template default 24). Overlay `delegation.max_spawn_depth: 2` (helpers may run their own helpers),
  `max_concurrent_children: 16`.
- Link heartbeat gains `capacity: {max_runs, running, queued, max_helpers, helpers_running}`.
- Link: a 429 from `/v1/runs` never fails the task: the run waits in a local FIFO queue, task status
  `queued` with text "Waiting for a free slot on <server>", retried as slots free (and every 15 s),
  for up to 6 h, then fails with a clear message.
- `synus-agent.service`: `MemoryHigh=90%` (soft) so one runaway job slows instead of killing the box.

### 6.2 Hub scheduling
- `ResolveServer` scores free capacity first (`max_runs - running - queued`), then CPU/mem; a full
  server is skipped for new chats/missions when another ready server has room.
- Projects: `max_parallel` per project (default 4, 1..32). Tasks in DIFFERENT threads of one project may
  run together up to that number; same thread stays one-at-a-time (steer). Project stays pinned to its server.
- Limits raised (constants, also env-overridable): `MaxActiveChildren` 8→64, `MaxDelegationDepth` 3→4,
  `MaxFleetLanes` 16→128, fleet `max_parallel` default 4→16 clamp 128, link delegate `MaxConns` 16→128,
  helpers per task (link + hub book) 64→256, cloud `MaxPerUser` 2→8.
- LLM proxy: daily budget default 50,000 per user (env still overrides), per-server 600→3,000/min,
  counter persisted in the DB (`llm_usage_daily(user_id, day, count)`) so restarts/replicas agree.
- Sync: link stream buffers 64→512, browser buffer 128→1,024, Postgres pool `max_conns` 32
  (env `SYNUS_PG_MAX_CONNS`), `agent_step` events coalesced to ≤ 4/s per agent.

### 6.3 Spreading big jobs across servers
- Server agents get the fleet: SYNUS.md tells the agent to split big jobs across servers with
  `synus-delegate --target auto|tag:<t>|<server>` (many at once) and to use local helpers inside each.
- Run context lists up to 100 servers with capacity (`free_slots`).

### 6.4 Web for hundreds of agents
- New **Fleet** page `/fleet`: every running/queued/waiting agent and task across all servers and
  projects, grouped by server (capacity bar `12/24 runs · 40 helpers`) or by project; filters
  (Needs you / Working / Queued / Done); virtualized list; click opens the chat or helper.
- `AgentsPanel`, sidebar agent tree and `PlanLanes` virtualize long lists (render only visible rows).
- Types: `NodeCapacity {max_runs, running, queued, max_helpers, helpers_running}` on the node object
  as `capacity?`; `Project.max_parallel?`; `GET /api/fleet` → `{servers:[{id,name,status,capacity}],
  tasks:[{id,thread_id,project_id,node_id,title,status,agents_running,agents_total,needs_you}]}`.

## 7. Shared memory (one brain per user across all servers and agents) — v1.2

Problem: every server runs its own Hermes with its own MEMORY.md / session search, so 10 servers =
10 separate memories. Goal: one user-scoped memory on the hub that every agent on every server reads
before acting and writes to while working; plus a live notes board per task/mission for helpers.

### 7.1 Store (hub; sqlite + pg, next free migration; no new service)
- `memories(id, user_id, project_id, thread_id, node_id, task_id, agent_id, kind, text, tags jsonb,
  importance smallint 1-5, source, created_at, updated_at, embedding)`; kind ∈ fact|decision|result|
  file|preference|note. `embedding`: pgvector `vector` column when the extension exists (create
  extension if allowed), else a `bytea`/BLOB float32 array scored in Go (cosine, brute force capped by
  recency + FTS prefilter). Always also full-text indexed (pg tsvector / sqlite fts5).
- `mem_entities(id, user_id, name, type, aliases jsonb, summary, updated_at)`,
  `mem_edges(id, user_id, src, dst, rel, memory_id, created_at, valid_until)` (temporal facts).
- `notes(id, user_id, board_id, author, text, created_at)`; board_id = mission thread id or root task id.
- Dedup: same user + near-identical text (normalised hash, or cosine ≥ 0.95) updates instead of insert.

### 7.2 Embeddings + extraction (hub) — as built (`engine-go/internal/memory`)
- Embeddings: the hub's local embedder `internal/embed` (384-dim; all-MiniLM-L6-v2 ONNX when
  `SYNUS_MODEL_PATH` points at the model, else the deterministic hash fallback). No user key and no
  API cost. Add waits at most 250 ms for the vector (so cosine dedup applies), else it is queued;
  a backfill loop embeds rows saved without one. Search embeds the query for at most 400 ms, else
  runs on full-text only.
- Extraction: after a `result`/`decision`/`fact` memory is saved, a background worker asks a cheap
  model of the user's hub-stored key for entities and relations (mem_entities/mem_edges); max 60
  calls per user per hour, skipped when the user has no key.
- Dedup (store): same user + same normalised text (case, whitespace, trailing punctuation ignored)
  or cosine >= 0.95 with the same embed model -> no new row; the existing one is touched and
  `{id, duplicate:true}` returned.
- Search budget: a node search answers within 800 ms (`memory.SearchBudget`) with whatever is ready
  (`partial:true` when cut short); the user search gets 3 s.
- Hub writes (linkhub `memory_hook.go` -> httpapi `memoryHook`): every stored `task_summary` event
  is saved as a `result` memory (source `task_summary`) and every accepted mission report as
  `result` (report/done) or `note` (block) (source `mission_report`), text prefixed
  `Task "<title>": `. The agent plugin also saves its final answer (7.4); identical text dedupes.
- Run context: `run.context.memory` = the top 8 shared memories (Source = provenance, e.g.
  `decision, server alpha, 2026-11-20`) FIRST, then the older message / task-summary recall
  (Source `message` / `task_summary`), deduplicated by text, at most 12 snippets in one ~6 KB budget.

### 7.3 Node API (agent -> hub) — as built (`engine-go/internal/httpapi/memory.go`)
Auth: the same tokens the hub LLM proxy accepts, in `Authorization: Bearer` or `x-api-key` — the
per-run scoped token `snl_s.<claims>.<sig>` (user, node, task from the claims; the task must be live
on that node or finished < 10 min ago, so the agent can save its final summary) or the node's
legacy LLM token `snl_<hash>.<sig>` (user and node from the node row; task, when needed, from
`X-Synus-Task-Id`, checked to be on that node). Never the node token. Provenance (node, task,
thread, project) always comes from the token, never the body. 600 calls per node per minute (429).
Errors: 401 `unauthorized`, 403 `task_not_active` / `task_not_on_node` / `account_suspended` /
`board_not_allowed`, 400 `query_required` / `invalid_memory` / `invalid_note` / `task_required`,
503 `memory_unavailable` (store without shared memory).

| Method | Path | Body | Reply |
|---|---|---|---|
| POST | `/api/node/memory/search` | `{query, k?<=20, project_id?, kinds?}` | `{memories:[{id,text,kind,score,node,task_id,agent?,created_at}], entities:[{name,type,summary}], partial}` |
| POST | `/api/node/memory/add` | `{text, kind, tags?, importance?1-5, agent?}` | 201 `{id, duplicate}` |
| GET | `/api/node/notes/{board}` | — | `{board, notes:[{id,board_id,author,text,created_at}]}` |
| POST | `/api/node/notes/{board}` | `{text, author?}` (author default = server name) | 201 `{id}` |

`agent` = optional free-form id of the agent/helper that wrote it (<= 64 chars, stored as `agent_id`).
`{board}` = the run's board (mission thread id when the root task's thread has a mission, else the
root task id), `current`, or any task/thread id of the run's own ancestor chain (resolved to the
board). Limits: text <= 4000 chars (memory) / 2000 (note); kind default `fact`; times are unix ms.

User API (session auth, owner-scoped; 503 `memory_unavailable` without shared memory):
- `GET /api/memory?q=&kind=&project=&server=&before=&limit=` — browse (newest first) or, with `q`,
  search; `{memories:[memory + node_name, project_name, embedded], partial}`; `kind` comma list,
  `before` unix ms, `limit` <= 100 (default 50).
- `DELETE /api/memory/{id}` — 204.
- `GET /api/memory/entities?q=&limit=` — `{entities:[...]}`.
- `GET /api/memory/graph?entity=&limit=` — `{entity, entities, edges:[... valid_until], memories}`.
- `GET /api/notes/{board}` / `POST /api/notes/{board}` `{text}` — the panel's "Team notes"; board =
  one of the user's thread or task ids (404 otherwise); user notes have author `you`.

### 7.4 Agent (Hermes) — `synus` memory provider + tools
- A Hermes memory provider plugin (use the existing provider interface) set as `memory.provider: synus`
  in the overlay: prefetch = `memory/search` with the turn's text (top 6, ≤ 1.5 KB injected as
  "Shared memory (all your servers)"), on task end = save the final summary as a `result` memory.
- Tools for every agent and helper: `synus_memory_search(query)`, `synus_memory_save(text, kind)`,
  `synus_notes_read()`, `synus_notes_add(text)` (board = current mission/root task, so helpers share findings live).
- Local MEMORY.md stays as a cache; nothing breaks when the hub is unreachable (provider fails soft).

### 7.5 Web
- Memory page `/memory`: search box, filters (kind, project, server), entity chips, delete; a small
  graph view of an entity's neighbours. Notes board shown inside MissionBar / helper page ("Team notes").
