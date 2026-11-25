# Phase 2 routines + triggers — shared design (session p2-routines, branch claude/p2-routines-f935f1)

Worktree: <repo>\.claude\worktrees\p2-routines-f935f1

## Contract (already written, compile-checked)
- `engine-go/internal/contracts/routines.go` — Routine, RoutineRun, Trigger, TriggerEvent, BotUsageDay,
  RoutineStore, BotUsageStore, SystemMeta* constants.
- `engine-go/internal/wire/routine.go` — KindRoutineReport "routine_report", RoutineReport, RunRoutine;
  `wire.RunData.Routine *RunRoutine`; `wire.CapRoutines = "routines"`.
- NEW SHARED: `contracts.Message.Meta string` (JSON, <= 4KB) and `wire.Message.Meta json.RawMessage`
  (`meta` in the API). Migration 028 adds `messages.meta text NOT NULL DEFAULT ''` (pg) and the SQLite vault
  messages table gets a lazy `meta` column. System lines = Role "system", AuthorKind "system", readable
  Content + Meta `{"type":"routine_created"|"routine_ran", ...}`. Other phases (channels: messaged /
  message_from) can reuse Message.Meta instead of inventing a second mechanism.

## Migration 028_routines (pg) / SQLite lazy tables in control.db (store/routines.go)
- routines(id, user_id FK users cascade, bot_id, name, instruction, schedules jsonb/text '[]', enabled,
  created_by, created_task_id, thread_id, next_run_at bigint ms, last_run_at, legacy_node_id, legacy_job_id,
  created_at, updated_at) + index (enabled, next_run_at), (user_id, bot_id)
- routine_runs(id, routine_id FK cascade, user_id, bot_id, kind, trigger_id, event_id, task_id, state,
  outcome, summary, quiet, scheduled_for, started_at, finished_at) + index (user_id, routine_id, started_at),
  (state, started_at), (user_id, task_id)
- triggers(id, user_id, routine_id FK cascade, kind, name, token_hash UNIQUE, token_hint, secret, enabled,
  per_hour, last_fired_at, created_at, updated_at)
- trigger_events(id, trigger_id FK cascade, user_id, dedupe_key, status, run_id, payload, received_at);
  partial UNIQUE (trigger_id, dedupe_key) WHERE status='accepted'; index (trigger_id, received_at)
- llm_usage_daily: + bot_id text NOT NULL DEFAULT '', tokens_in, tokens_out bigint; PK -> (user_id, day, bot_id).
  IncrLLMUsage keeps working (bot '' row) and returns the user's day total across bots.
- messages.meta text NOT NULL DEFAULT ''

## Hub runtime (engine-go/internal/orch/routine.go)
- `StartRoutines()` ticker (20s, `routineNow` replaceable clock), cloned from missions: DueRoutines -> re-read
  -> ClaimRoutine(seen next_run_at -> next cron time after now) -> start run. CAS loser does nothing.
- Each run: RoutineRun row (state running) -> hidden thread (CreateThread Kind "routine", BotID, created once,
  stored in Routine.ThreadID) -> user message with the hub-written run input (TaskID set) -> Task{Origin
  routine (trigger runs: OriginTrigger), BotID, ThreadID hidden, Title "Routine · <name>", Prompt = input}
  -> SetRoutineRunTask -> launch. buildRun: thread kind routine => run.Messages = only this task's message,
  FreshSession=true, run.Routine (node has CapRoutines) with ReportKey = taskID + "." + random nonce.
  cloudagent conversation(): thread kind routine => only this task's messages.
- Where it runs: bot.NodeID "cloud" => cloud runner (httpapi registers `orch.SetCloudRunner`); a pinned node
  offline/gone => run recorded Outcome skipped, Summary "Server <name> is offline" (no task); "" (Auto) =>
  any online server of the user, else cloud when available, else skipped "No server online".
- Finish (afterTerminal hook + linkhub finish + a reconcile pass each tick over OpenRoutineRuns whose task is
  terminal, so cloud runs and hub restarts are covered): FinishRoutineRun CAS (only the winner posts):
  failed/stopped task => OutcomeFailed; run.Quiet or reply's last line is exactly `[quiet]` => OutcomeQuiet
  (nothing posted); else OutcomePosted: into the bot's DM (create the DM like handleBotDM when
  DMThreadID==""): first a system line Meta routine_ran, then the result as Role assistant, AuthorKind bot,
  AuthorBotID. Emit KindMessage for both. Test runs (Kind test) post the same way.
- Quiet: link -> `routine_report` event {task_id, kind:"quiet", reason} -> orch.RoutineReport ->
  MarkRoutineRunQuiet.

## HTTP (engine-go/internal/httpapi/routines.go, hooks.go) — document in docs/SYNUS-API.md
User (s.auth):
- GET /api/bots/{id}/routines -> {routines:[routine]}; GET /api/routines?bot=
- POST /api/bots/{id}/routines {name, instruction, schedules:[{cron,tz}], enabled?} -> 201 routine
- GET/PATCH/DELETE /api/routines/{id}  (PATCH: name, instruction, schedules, enabled)
- POST /api/routines/{id}/test -> 202 {run}
- GET /api/routines/{id}/runs?limit= -> {runs:[run]}
- GET/POST /api/routines/{id}/triggers  (POST {name, secret?, per_hour?} -> 201 {trigger, token, url} token shown once)
- PATCH/DELETE /api/triggers/{id}; GET /api/triggers/{id}/events
- POST /api/nodes/{id}/schedules/{job}/move-to-routine {bot_id?} -> 201 routine (node job disabled via the existing frame)
- GET /api/bots/{id}/usage?days=7 -> {days:[{day,requests,tokens_in,tokens_out}], total:{...}}
Node (task-scoped snl_ token, like /api/node/memory; bot = the run's task's bot):
- GET /api/node/routines -> {routines}
- POST /api/node/routines {name, instruction, schedules} -> 201 routine, ALWAYS enabled=false, created_by bot,
  + system line Meta routine_created in the bot's DM (web shows Enable choice card)
- PATCH /api/node/routines/{id} {name?, instruction?, schedules?, enabled:false only}
Public:
- POST /hooks/{token}  (no auth; sha256(token) lookup; 64KB body cap; optional HMAC-SHA256 over body in
  X-Synus-Signature or X-Hub-Signature-256 "sha256=<hex>"; per-trigger hourly cap + per-IP limiter; dedupe by
  X-Synus-Delivery / X-GitHub-Delivery / Idempotency-Key else sha256(body)) -> 202 {status, run_id?};
  duplicate -> 200 {status:"duplicate"}; 401 bad signature; 404 unknown; 429 rate limited.
  Payload is injected into the run input fenced as UNTRUSTED data.

JSON shapes (snake_case):
routine = {id, bot_id, name, instruction, schedules:[{cron,tz}], enabled, created_by:"user"|"bot",
  next_run_at (RFC3339|null), last_run_at, thread_id, legacy_job_id?, created_at, updated_at, runs?:[run] (GET one: last 20)}
run = {id, routine_id, kind:"scheduled"|"test"|"trigger", state:"running"|"done", outcome:""|"quiet"|"posted"|"failed"|"skipped",
  summary, task_id, thread_id, trigger_id?, started_at, finished_at}
trigger = {id, routine_id, kind:"webhook", name, token_hint, has_secret, enabled, per_hour, last_fired_at, created_at}
Live events (user-wide, emitUser): routine_updated {routine}, routine_deleted {id}, routine_run {run}.

## Agent / link
- `agent/overlay/bin/synus-routine quiet --task <report key> "<reason>"` -> ~/.synus/routines/<key>.json
  (SYNUS_ROUTINES_DIR override), atomic write, like synus-mission.
- link: CapRoutines in hello; run.routine -> instructions block with the key + how to go quiet; at run end read
  the file for exactly that key -> event routine_report; delete file.
- plugin tools routine_create / routine_list / routine_update in agent/overlay/plugins/synus calling the node
  routes above (reuse the auth/origin resolution of agent/tools/synus_memory.py, do not edit that file).
- SYNUS.md: prefer routines over cron for recurring work (cron = legacy server jobs).
