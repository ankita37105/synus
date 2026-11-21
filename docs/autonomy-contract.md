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
