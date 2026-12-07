# Hermes api_server: captured event streams

Raw fixtures from a REAL `synus gateway run` (agent/ in this repo; `/health` reports the build) with its API server on
loopback, driven against a scenario LLM (`capture/capture_stub.py`, built on `tests/e2e/stub_llm.py`). Nothing here is
hand-written: `<name>.sse` is the byte-for-byte response body (keepalive comments included, only the timing differs
run to run), `<name>.json` is the request/response log plus the parsed events.

Regenerate (a busy PC needs minutes for the first turn; the driver waits for warm-up):

    # SYNUS_AGENT_VENV defaults to agent/.venv (the venv with agent/ installed)
    python link/internal/link/testdata/hermes/capture/capture.py
    # subset:  CAPTURE_ONLY=run_tool,cron      clarify needs: CAPTURE_CLARIFY=1   cron wait: CAPTURE_CRON_WAIT=90

Run ids, timestamps and session ids differ per capture. Fixtures were assembled from several runs (run_clarify,
run_session_followup*, session_stream_tool_failed, and cron_jobs come from later, partial runs), so ids do not match
across files.

## Fixtures

| File | Scenario | What it shows |
|---|---|---|
| run_text | plain turn, `Idempotency-Key` | deltas then `run.completed` |
| run_text_reattach | `GET events` with `Last-Event-ID: 2` | only seq>2 replayed; also `.json` holds idempotent replay (202 `replayed:true`) and key reuse with another body (409 `idempotency_key_conflict`) |
| run_tool | terminal `echo` | `tool.started`, `tool.completed` (error false) |
| run_tool_failed | terminal `ls` of a missing dir | `tool.completed` with `error:true` (there is NO `tool.failed` on /v1/runs) |
| run_approval_approve / _deny | dangerous `rm -rf` | `approval.request`, POST `/approval`, `approval.settled`; deny gives `tool.completed error:true` and the run still completes |
| run_clarify | `clarify` tool (opt-in toolset) | `clarify.request`, POST `/clarify`, `clarify.settled` |
| run_steer | POST `/steer` during a tool | `run.steered` |
| run_stop | POST `/stop` during `sleep 60` | `run.cancelled` |
| run_session_followup(_1,_2) | two runs, same `X-Hermes-Session-Key` | both runs share one `session_id`; `/api/sessions/{id}/messages` shows turn 1 then turn 2 |
| session_stream_tool_failed | POST `/api/sessions/{id}/chat/stream` | the OTHER SSE surface (named `event:` lines): `tool.failed`, `assistant.*` |
| cron_jobs | `/api/jobs` list/create/get/patch/pause/resume/run/get/delete | `/run` only marks the job due; the 60s scheduler tick runs it (`last_status:"ok"` about a minute later) |
| admin_endpoints | health, models, capabilities, toolsets, sessions, 7 probes of assumed-but-missing paths | see below |
| capture-stub-requests*.jsonl | what the LLM received | tool names offered, last user text |

## /v1/runs event stream (GET /v1/runs/{id}/events)

Framing: `: open`, then `id: <seq>\ndata: <json>\n\n` per event (no `event:` line; the name is `data.event`),
`: keepalive` comments (can be dozens before the first event on a slow warm-up), and `: stream closed` after the terminal
event. Reconnect with `Last-Event-ID: <seq>` (or `?last_seq=`); if the backlog was trimmed a `replay.truncated`
event (`oldest_retained_seq`, `requested_seq`) comes first. Every event carries `event`, `run_id`, `timestamp`
(float seconds), `seq` (0-based).

| event | extra payload fields |
|---|---|
| message.delta | `delta` |
| tool.started | `tool`, `preview`, `tool_call_id` |
| tool.completed | `tool`, `duration` (always 0 observed), `error` (bool), `tool_call_id`, `preview` (empty observed; no error text) |
| approval.request | `kind:"approval"`, `prompt_id`, `execution_generation`, `command`, `description`, `choices` (`once`,`deny`,`session`,`always`) |
| approval.settled | `prompt_id`, `execution_generation` |
| clarify.request | `kind:"clarify"`, `prompt_id`, `execution_generation`, `question` (has an appended "Reply skip" line), `choices` (first may be suffixed "(Recommended)"), `multi_select` |
| clarify.settled | `prompt_id`, `execution_generation` |
| run.steered | `accepted` |
| run.completed | `output`, `usage{input_tokens,output_tokens,total_tokens}`, `runtime{provider,model,route_source}`, `completed`, `partial`, `interrupted` |
| run.cancelled | `completed:false`, `interrupted:true`, `turn_exit_reason:"interrupted_by_user"` |
| run.failed / run.stopped / run.interrupted | not produced by any scenario (driver treats them as terminal; check `api_server_runs.py` before relying on the names) |
| replay.truncated | `oldest_retained_seq`, `requested_seq` |

Notes for the runner:
- The final text is in `run.completed.output` AND in the deltas; deltas after a tool start with `"\n\n"`.
- `run.cancelled` has no `output`; `GET /v1/runs/{id}` after stop has `output:""`.
- `tool.completed.error` is the only failure signal; a denied approval and a non-zero exit both set it.
- No `run.started` and no `tool.progress` / `tool.failed` / reasoning events were seen on /v1/runs.

## Control calls (all `Authorization: Bearer <API_SERVER_KEY>`)

| call | body | response |
|---|---|---|
| POST /v1/runs | `{"input":...}`; headers `X-Hermes-Session-Key`, `Idempotency-Key` | 202 `{run_id,status:"started",replayed}`; header echoes `X-Hermes-Session-Key` |
| GET /v1/runs/{id} | | `{object:"hermes.run",status,session_id,admission_id,execution_generation,output,usage,runtime,pending_controls[],created_at}` |
| POST /v1/runs/{id}/approval | `{request_id: <prompt_id>, execution_generation, choice}` (these 3 keys exactly) | 200 `{run_id,status:"resolved",prompt_id}` |
| POST /v1/runs/{id}/clarify | `{request_id: <prompt_id>, execution_generation, answer}` | 200 `{run_id,status:"resolved",prompt_id}` |
| POST /v1/runs/{id}/steer | `{"input":...}` | 200 `{object:"hermes.run.steer",run_id,accepted}` |
| POST /v1/runs/{id}/stop | `{}` | 200 `{run_id,status:"stopping",admission_id}` (then `cancelled`) |
| POST /v1/runs/{id}/resolve-unknown | exists, not exercised | |

Session behaviour: with the same `X-Hermes-Session-Key` the run's `session_id` is the session created by the FIRST run
of that key (`run_session_followup_2` and, in the older files, every scenario share one id), and the second run sees the
first turn as history, so the link should send only the new input once a session exists. The approval id is called
`prompt_id` in events but `request_id` in the reply body.

## session chat stream (POST /api/sessions/{id}/chat/stream, body `{"message":...}`)

Named SSE (`event: X` / `data: {...}`), payloads always include `session_id`, `run_id`, `seq`, `ts`.
Seen: `run.started` (`user_message`, `runtime`), `message.started` (`message{id,role}`), `tool.started` (`message_id`,
`tool_name`, `preview`, `args`), `tool.failed` (`message_id`, `tool_name`, `preview:null`, `args:null`),
`assistant.delta` (`message_id`, `delta`), `assistant.completed` (`content`, flags, `runtime`), `run.completed`
(`messages[]` full transcript delta), `done`. Source also defines `tool.progress` (`message_id`, `tool_name`,
`delta`), `approval.request/settled`, `clarify.request/settled` (api_server.py:3122, session_api_turn.py:397) but
the capture did not trigger them. Slow: the failed-tool turn took ~100s on the loaded PC.

## Cron / admin

Cron (`/api/jobs`): list `{jobs:[]}`; create body `{name,schedule:"every 1h",prompt,deliver:"local"}` returns
`{job:{id,name,prompt,skills,schedule{kind,minutes,display},enabled,state,last_run_at,last_status,last_error,
next_run_at,deliver,repeat{times,completed},...}}`; PATCH/pause/resume/run return the same `{job}`; DELETE `{ok:true}`.
`/run` does not execute synchronously and returns no run id or stream. Jobs run with `approvals.mode` of the agent
config; the cron output is not exposed by any HTTP endpoint (no `/api/jobs/{id}/output`).

Admin that exists: `/health`, `/health/detailed`, `/v1/health`, `/v1/models`, `/v1/capabilities`, `/v1/toolsets`
(read-only list `{name,label,description,enabled,configured,tools[]}`), `/v1/skills` (see bug below),
`/api/model/options`, `/api/sessions` (+ `/{id}`, `/{id}/messages`, PATCH/DELETE, fork, model lock, chat, chat/stream).
`/v1/capabilities` reports `admin_config_rw:false, jobs_admin:false, memory_write_api:false, audio_api:false`.

## Endpoints the plan assumed that do not exist (all 404 on this build)

`/api/memory`, `/v1/memory` (no memory read/write HTTP API; `memory_write_api:false`), `/api/skills`,
`/api/toolsets` (the real paths are `/v1/skills`, `/v1/toolsets`), `/api/doctor`, `/api/config`, `/api/platforms`
(only `POST /api/platforms/{platform}/events`, a callback). No toolset/skill enable-disable endpoint, no platform
(Telegram/Discord) management endpoint, no cron output endpoint. The Telegram/Discord panel, memory view and doctor
must go through config files / `synus` CLI on the node, not the API server.

Also not as assumed: `tool.failed` and `tool.progress` do not exist on `/v1/runs` (use `tool.completed.error`);
`clarify` is NOT in the api_server toolset (`toolsets.py` "hermes-api-server" excludes it), so no `clarify.request` is
ever emitted unless the node config adds `platform_toolsets: {api_server: [hermes-api-server, clarify]}`.

## Product bug found (not fixed, product code out of scope)

`GET /v1/skills` returns 500 `Failed to enumerate skills`: `api_server.py:2389` calls
`find_all_skills(skip_disabled=False, include_editorial=True)` but `tools/skills_tool.find_all_skills` has no
`include_editorial` parameter (TypeError in agent log). Recorded in admin_endpoints.json.
