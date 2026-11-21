# Agent panel contract (mission control for subagents)

Status: contract v1, 2026-11-19. Single source of truth for the six parallel implementers
(HUB, LINK, HERMES, WEB-DATA, WEB-UI, INTEGRATION). If something here is wrong or missing,
do not improvise a different shape: put it in your report under "needs" and keep to this
document until it is updated. Chat `mode` handling (fast/deep/team selection, prompts) is out of
scope and owned elsewhere; nothing below changes it.

Goal: when one task fans out to many subagents (for example "do the SEO for abc.com" spawning
10 children on Hermes), the user sees every subagent live and controls each one: status, current
step, tool calls and logs, outputs and files, tokens and cost; message it, pause/resume, stop,
retry with an edited goal (optionally another model), answer its approvals, spawn a new agent;
pause all / stop all; a final merged summary; and a notice when an agent needs the user.

---

## 0. How subagents flow today (verified 2026-11-19)

| Layer | What exists | Gap |
|---|---|---|
| Hermes `agent/tools/delegate_tool.py`, `delegate_tool_child_run.py`, `delegate_tool_progress.py` | `delegate_task` spawns children in threads (`delegation.max_concurrent_children`, default 10, `tools/delegate_tool_config.py`). Progress callback emits `subagent.spawn_requested`, `subagent.start`, `subagent.text`, `subagent.tool`, `subagent_progress`, `subagent.complete` (complete carries tokens, cost, files, summary). | none for events; control is the gap |
| Hermes `agent/tools/delegate_tool_registry.py` | Live registry `_active_subagents[subagent_id]` with the child `agent`; `steer_subagent(id, text)` (queued at next iteration boundary), `interrupt_subagent(id)` (hard interrupt), `list_active_subagents()`, global `set_spawn_paused()`. | no per-child pause; not reachable over HTTP |
| Hermes `agent/agent/subagent_lifecycle.py` | Public `SubagentLifecycle.launch(request)` builds a child of a parent agent (goal, context, model, provider, role, toolsets) and runs it on an executor. | not reachable over HTTP; result not fed back to the parent |
| Hermes `agent/gateway/session_ancillary.py` | Desktop RPC `subagent.list/tail/steer/interrupt` (session-scoped, not `/v1/runs`). | wrong transport for the link |
| Hermes `agent/gateway/platforms/api_server_runs.py` `_make_run_event_callback` | `/v1/runs/{id}/events` SSE forwards only `subagent.start` and `subagent.complete` (keys `_SUBAGENT_EVENT_KEYS`); `subagent.tool`, `subagent.text`, `subagent_progress` are dropped. | no per-agent steps/logs |
| Link `link/internal/link/runner.go` `mapEvent` | Maps `subagent.start/complete` to one `subagent_delta {subagent_id, goal, state, text?}`. | |
| Hub `engine-go/internal/linkhub/events.go` | `subagent_delta` relayed and persisted to the sync log unchanged (`relayEvent`). No agent endpoints. | |
| Cloud `engine-go/internal/cloudagent` | No subagents at all (no delegate tool). | see section 9 |
| Fleet `engine-go/internal/orch/delegate.go` | Cross-server delegation makes child *tasks* (`task.parent_task_id`), rendered as nested `TaskBlock`. | not shown as agents |
| Web `state/live.svelte.ts` | `live.subagents[task_id]: SubagentRow {id, goal, state, text}` from `subagent_delta`. | |
| Web UI | `SubAgentCard.svelte` (collapsible tail), used by `TaskBlock.svelte` and `PlanLanes.svelte` (fleet lanes). | no controls |

Approvals (`approval_request`) and clarify questions (`clarify_request`) are task-scoped today and
answered with `POST /api/tasks/{id}/respond`. That stays; this contract only tags them with the
agent that raised them.

---

## 1. Data model

IDs: `agent_id` is the Hermes `subagent_id` (opaque string). Every id crossing an API is checked
against `^[A-Za-z0-9_.:-]{1,128}$` (same as `approvalIDPattern`). The root agent (the task's own
run, "maya") is NOT a SubAgent row; its steps stay in the existing `step` events.

### 1.1 TypeScript (WEB-DATA appends to `web-panel/src/lib/api/types.ts` verbatim)

```ts
// ---- agent panel (docs/agent-panel-contract.md) ----
export type AgentStatus = 'queued' | 'running' | 'waiting' | 'paused' | 'done' | 'failed' | 'stopped';
/** "hermes" = a delegate_task child on the server; "task" = a delegated child task (task.parent_task_id), shown read-mostly */
export type AgentKind = 'hermes' | 'task';
export type AgentAction = 'message' | 'pause' | 'resume' | 'stop' | 'retry';

export interface AgentStep {
	step_id: string;
	title: string;
	state: 'running' | 'done' | 'error';
	tool?: string;
	/** command, url, file path or short result preview (<= 2 KB) */
	detail?: string;
	started_at: number; // unix ms
	elapsed_ms: number;
}

export interface AgentFile {
	path: string;
	action: 'read' | 'written';
	/** set when the file was uploaded to the hub (file event with agent_id); open with the files API */
	file_id?: string;
}

export interface AgentLogLine {
	/** "agent" = streamed output text, "user" = a message the user sent it, "system" = Synus notes (paused, retried...) */
	role: 'agent' | 'user' | 'system';
	text: string;
	at: number; // unix ms
}

export interface SubAgent {
	id: string;
	task_id: string;
	/** parent SubAgent id for grandchildren; null = child of the task's root agent */
	parent_id: string | null;
	kind: AgentKind;
	/** short display name: "Agent 3" by spawn order, or the name given at spawn */
	name: string;
	/** Hermes delegate role ("leaf" | "orchestrator" | free text); may be empty */
	role: string;
	goal: string;
	status: AgentStatus;
	/** title of the running step, or "" */
	current_step: string;
	/** newest last, capped at 200 on the client */
	steps: AgentStep[];
	started_at: number | null; // unix ms
	ended_at: number | null;
	tokens_in: number;
	tokens_out: number;
	cost_usd?: number;
	model: string;
	/** final summary from the agent (agent_finished), "" until then */
	summary: string;
	/** streamed output tail, capped at 64 KB on the client (oldest dropped) */
	output: string;
	files: AgentFile[];
	/** approval_id / clarify_id of the open question this agent raised; answer with api.respond */
	pending_approval?: string | null;
	error?: string;
	/** set on an agent started by retry: the agent it replaces, and 1-based attempt number */
	retry_of?: string | null;
	attempt: number;
	/** started from the panel (spawn) rather than by the agent itself */
	user_spawned: boolean;
	/** which controls the server allows right now (computed by the source; UI greys out the rest) */
	can: AgentAction[];
}

export interface AgentsSummary {
	total: number;
	running: number;
	waiting: number;
	paused: number;
	done: number;
	failed: number;
	stopped: number;
	queued: number;
	tokens_in: number;
	tokens_out: number;
	cost_usd: number;
}

export interface AgentsList {
	agents: SubAgent[];
	/** false: this task's runtime cannot run or control subagents (cloud task, old server) */
	supported: boolean;
	/** true when pause-all is in force (new spawns wait as "queued") */
	all_paused: boolean;
}

export interface SpawnAgentBody {
	goal: string;
	name?: string;
	role?: string;
	/** model id as the server knows it; omitted = the delegation default */
	model?: string;
	/** extra context handed to the child (<= 8000 chars) */
	context?: string;
}
export interface RetryAgentBody {
	/** edited goal; omitted = the same goal */
	goal?: string;
	model?: string;
	context?: string;
}

// sync payloads (kinds below are added to SyncKind)
export interface AgentSpawnedPayload { task_id: string; agent: SubAgent }
/** partial update: only the fields that changed, plus ids */
export interface AgentUpdatedPayload { task_id: string; agent_id: string; patch: Partial<SubAgent> }
export interface AgentStepPayload { task_id: string; agent_id: string; step: AgentStep }
export interface AgentMessagePayload { task_id: string; agent_id: string; line: AgentLogLine }
export interface AgentFinishedPayload {
	task_id: string;
	agent_id: string;
	status: 'done' | 'failed' | 'stopped';
	summary: string;
	error?: string;
	ended_at: number;
	tokens_in: number;
	tokens_out: number;
	cost_usd?: number;
	files: AgentFile[];
}
```

Also (append-only edits in `types.ts`, WEB-DATA):
- `SyncKind` gains `'agent_spawned' | 'agent_updated' | 'agent_step' | 'agent_message' | 'agent_finished'`.
- `ApprovalPayload` and the clarify payload gain `agent_id?: string` (the subagent that asked).
- `FileEvent`/file payload gains `agent_id?: string`.

### 1.2 Status mapping (LINK computes it; Hermes source)

| Hermes | AgentStatus |
|---|---|
| `subagent.spawn_requested`, waiting for a concurrency slot, or spawn while pause-all | `queued` |
| `subagent.start`, tool/text activity | `running` |
| an `approval.request` / `clarify.request` with this `subagent_id` is open | `waiting` (+ `pending_approval`) |
| paused at the pause gate (section 5) | `paused` |
| `subagent.complete` status `completed`/`success` | `done` |
| `subagent.complete` status `failed`/`error`/`timeout` | `failed` |
| `subagent.complete` status `interrupted`/`cancelled`, or stopped by the user | `stopped` |
| parent run ends (`run.completed/failed/cancelled/interrupted`) while the child is not final | `stopped` (LINK emits `agent_finished` for each open agent) |

`can` rules (LINK fills it; WEB-DATA recomputes the same rules for `kind:'task'` rows):
- running/waiting/queued: `message` (only while Hermes `accepting_steer`), `pause`, `stop`
- paused: `resume`, `stop`, `message` (queued for when it resumes)
- done/failed/stopped: `retry` (only while the task itself is not final)
- `kind:'task'`: `stop` only (maps to `POST /api/tasks/{child}/stop`)

Name: LINK assigns `name = "Agent N"` (N = 1-based spawn order within the task) unless the spawn
body or Hermes gave one. Grandchildren keep their own N within the same task.

---

## 2. Live events (browser sync stream and node `event` frames, same kinds)

All payloads carry `task_id`; the hub forces it to its own task id (as `relayEvent` does today).
Persisted in the sync log like every relayed event, so a reload or reconnect rebuilds the panel by
replay. Size: each payload <= 64 KB (hub hard limit stays `maxEventPayload` 1 MiB).

| Kind | Payload | Sent when |
|---|---|---|
| `agent_spawned` | `AgentSpawnedPayload` (full SubAgent, `steps: []`, `output: ""`) | first sight of a subagent (spawn_requested or start), user spawn, retry |
| `agent_updated` | `AgentUpdatedPayload` | status, `current_step`, tokens, `pending_approval`, `can`, `model` change. Coalesced: at most 2/s per agent |
| `agent_step` | `AgentStepPayload` | a child tool call starts or ends (upsert by `step_id`) |
| `agent_message` | `AgentMessagePayload` | streamed child text (coalesced to <= 4 KB and <= 2 events/s per agent), user messages to it (`role:"user"`), Synus notes (`role:"system"`: "Paused by you", "Retried as Agent 7") |
| `agent_finished` | `AgentFinishedPayload` | final state |

Compatibility: LINK keeps sending `subagent_delta` as well (same as today) so older panels still
show something; nodes without the `agents` capability send only `subagent_delta`. WEB-DATA must
upsert a SubAgent from a `subagent_delta` too (`state` running/done/error -> running/done/failed,
`text` appended to `output`, `can: []`), and must ignore `subagent_delta` for an agent it has
already seen via `agent_*` events. The legacy `live.subagents` map stays for `PlanLanes`.

Approvals: `approval_request` / `clarify_request` gain `agent_id` when Hermes raised them inside a
child. The agent also gets `agent_updated {status:"waiting", pending_approval:<id>}`; when settled,
`agent_updated {status:"running", pending_approval:null}`.

Notification: "an agent needs the user" = any SubAgent with `status:"waiting"`. Derived client-side
(no extra event).

---

## 3. Hub REST endpoints (HUB owns; all `s.auth`, owner-checked on the task's user)

| Method | Path | Body | Result |
|---|---|---|---|
| GET | `/api/tasks/{id}/agents` | – | 200 `AgentsList` |
| POST | `/api/tasks/{id}/agents` | `SpawnAgentBody` | 202 `{agent: SubAgent}` |
| POST | `/api/tasks/{id}/agents/{aid}/message` | `{text}` (1..16384 bytes) | 202 `{status:"queued"}` |
| POST | `/api/tasks/{id}/agents/{aid}/pause` | `{}` | 202 |
| POST | `/api/tasks/{id}/agents/{aid}/resume` | `{}` | 202 |
| POST | `/api/tasks/{id}/agents/{aid}/stop` | `{}` | 202 |
| POST | `/api/tasks/{id}/agents/{aid}/retry` | `RetryAgentBody` | 202 `{agent: SubAgent}` (the new agent) |
| POST | `/api/tasks/{id}/agents/pause-all` | `{}` | 202 |
| POST | `/api/tasks/{id}/agents/resume-all` | `{}` | 202 |
| POST | `/api/tasks/{id}/agents/stop-all` | `{}` | 202 (stops subagents only; the root agent goes on and merges what it has. "Stop everything" = existing `POST /api/tasks/{id}/stop`) |

Approve/deny an agent's approval: existing `POST /api/tasks/{id}/respond {approval_id, decision, choice?, text?}`. No new route.

Validation (400 `invalid_*`): `aid` pattern; `goal` 1..8000 runes; `name` <= 60 runes; `role` <= 40;
`model` `^[A-Za-z0-9._:/@-]{1,128}$`; `context` <= 8000 runes; `text` 1..16384 bytes.
Rate limit: 30 control calls per task per minute (429 `rate_limited`).

Errors (`writeErrCode`): 404 `task_not_found`, 404 `agent_not_found`, 409 `task_finished` (task
final; UI offers "Send as a new message" with the goal prefilled), 409 `not_supported` (cloud task
or node without `agents` cap), 409 `agent_finished` (pause/stop/message on a final agent),
409 `agent_running` (retry on a non-final agent), 409 `limit` (Hermes concurrency/depth limit),
503 `node_offline`, 502 `node_error` (ack not ok, message clipped to 200).

GET behaviour: answers from the hub's in-memory book (section 4.2). If the book has nothing for a
live node task (hub restarted), the hub asks the node (`agent_control {action:"list"}`) and fills
the book from the ack. Cloud task: `{agents:[], supported:false, all_paused:false}`. Finished task
after a hub restart: whatever the book has (often `[]`); the panel still has the data from sync
replay.

---

## 4. Hub internals (HUB owns)

### 4.1 Wire (new file `engine-go/internal/wire/agents.go`)

```go
const (
	CapAgents = "agents"
	FrameAgentControl = "agent_control"

	KindAgentSpawned  = "agent_spawned"
	KindAgentUpdated  = "agent_updated"
	KindAgentStep     = "agent_step"
	KindAgentMessage  = "agent_message"
	KindAgentFinished = "agent_finished"

	CodeAgentNotFound = "agent_not_found"
	CodeAgentFinished = "agent_finished"
	CodeAgentRunning  = "agent_running"
	CodeLimit         = "limit"
	CodeNotSupported  = "not_supported"
)

// AgentControlData is the data of an agent_control frame (hub -> node), always acked.
type AgentControlData struct {
	TaskID  string `json:"task_id"`
	AgentID string `json:"agent_id,omitempty"` // "" for spawn, list and *_all
	// Action: list | spawn | message | pause | resume | stop | retry | pause_all | resume_all | stop_all
	Action  string `json:"action"`
	Text    string `json:"text,omitempty"`    // message
	Goal    string `json:"goal,omitempty"`    // spawn, retry
	Name    string `json:"name,omitempty"`    // spawn
	Role    string `json:"role,omitempty"`    // spawn
	Model   string `json:"model,omitempty"`   // spawn, retry
	Context string `json:"context,omitempty"` // spawn, retry
}

// AgentControlReply is the ack body beyond {ref_id, ok, error?, code?}.
type AgentControlReply struct {
	Agent     json.RawMessage   `json:"agent,omitempty"`  // spawn, retry: the new SubAgent
	Agents    []json.RawMessage `json:"agents,omitempty"` // list
	AllPaused bool              `json:"all_paused,omitempty"`
	Status    string            `json:"status,omitempty"` // message: queued | rejected
}
```
LINK mirrors the same constants and structs in `link/internal/link/agents.go` (the link module
does not import engine-go). SubAgent JSON travels as raw JSON so the hub never re-shapes it.

### 4.2 Files

- NEW `engine-go/internal/wire/agents.go` (above).
- NEW `engine-go/internal/linkhub/agents.go`: `AgentBook` - in-memory, per task, map agent_id ->
  `json.RawMessage` SubAgent snapshot merged from events (spawned replaces, updated merges `patch`,
  finished merges, step updates `current_step` only; steps themselves are not kept on the hub).
  Caps: 64 agents per task, 2,000 tasks (LRU), drop a task 24 h after `agent_finished` of its last
  agent. API: `func (h *Hub) Agents(taskID string) (list []json.RawMessage, ok bool)`,
  `func (h *Hub) noteAgentEvent(taskID, kind string, payload json.RawMessage)`,
  `func (h *Hub) FillAgents(taskID string, list []json.RawMessage)`. Book also holds `allPaused` per task.
- EDIT `engine-go/internal/linkhub/events.go` (one case line): add the five `KindAgent*` kinds to
  the `relayEvent` case and call `h.noteAgentEvent` there.
- NEW `engine-go/internal/httpapi/agents.go` + `agents_test.go`: `func (s *server) registerAgents(mux *http.ServeMux)` and the handlers. Node path: owner-check task, reject final (`task_finished`), cloud (`t.NodeID == cloudagent.NodeID` -> `not_supported`), node cap (`wire.HasCap(node.Caps, wire.CapAgents)`), online, then `s.deps.Link.Request(ctx, t.NodeID, wire.FrameAgentControl, data, ackWait)`; map ack `code` to the HTTP errors in section 3.
  `kind:'task'` rows are NOT served by the hub (the web derives them from `live.tasks`).
- EDIT `engine-go/internal/httpapi/api.go`: one line `s.registerAgents(mux)` next to the Tasks routes.
- No store/schema change in v1.

Tests: `go test -tags sqlite_fts5 ./internal/httpapi/ -run Agents` and `./internal/linkhub/ -run Agent`.

---

## 5. Node daemon (LINK owns)

Files: NEW `link/internal/link/agents.go` + `agents_test.go`; NEW `link/internal/hermes/subagents.go`
(+ test). Minimal EDITS: `protocol.go` (only if a const must live there; prefer agents.go),
`runner.go` `mapEvent` (route every `subagent.*` event and the `subagent_id` of approval/clarify
events to `h.mapAgentEvent(t, ev)`, keep the existing `subagent_delta` emission), `handlers.go`
(dispatch `agent_control` -> `h.handleAgentControl`), caps list (add `CapAgents` only when the
agent answers `GET /v1/runs/{id}/subagents`, probe once per agent start like other caps).

Per-task book on the node (`taskState.agents`): SubAgent snapshots built from Hermes events, used
for `list`, for `can`, for spawn-order names, for coalescing text/updates, and for closing open
agents when the run ends.

`handleAgentControl(f Frame)`: decode `AgentControlData`; task not running here -> ack code
`not_running`; wait for the run id (`waitRunID`, 5 s) -> else `busy`; then call Hermes:

| action | Hermes call (section 6) |
|---|---|
| list | `GET /v1/runs/{run}/subagents` merged with the book (book wins for display fields) |
| spawn | `POST /v1/runs/{run}/subagents {goal, name?, role?, model?, context?}` |
| message | `POST /v1/runs/{run}/subagents/{sid}/steer {input}` -> ack `{status}`; on queued also emit `agent_message {role:"user"}` |
| pause / resume / stop | `POST /v1/runs/{run}/subagents/{sid}/pause` / `resume` / `stop` |
| retry | `POST /v1/runs/{run}/subagents {goal, model?, context?, retry_of: sid}` |
| pause_all / resume_all / stop_all | `POST /v1/runs/{run}/subagents/pause-all` / `resume-all` / `stop-all` |

Hermes HTTP status -> ack code: 404 -> `agent_not_found`, 409 body `code` passed through
(`agent_finished`, `agent_running`, `limit`, `not_running`), 501/405 -> `not_supported`.
Text limits as steer (`maxSteerBytes` 16 KB).

Event mapping (Hermes SSE -> link events), all with `agent_id = subagent_id`:
- `subagent.spawn_requested` / `subagent.start` -> `agent_spawned` (first time) else `agent_updated {status}`
- `subagent.tool` (started/completed, new on the SSE) -> `agent_step` + `agent_updated {current_step}`
- `subagent.text` -> `agent_message {role:"agent"}` (coalesced) and output tail in the book
- `subagent.update` (new: paused/resumed/queued/tokens) -> `agent_updated`
- `subagent.complete` -> `agent_finished` (tokens `input_tokens/output_tokens`, `cost_usd`, `files_read/files_written` -> `files`, `summary`, status per 1.2)
- `approval.request` / `clarify.request` with `subagent_id` -> existing events plus `agent_id`, and `agent_updated {status:"waiting", pending_approval}`; settled -> back to running
- `file` events the link uploads while a child is the active tool owner carry `agent_id` when Hermes says so (best effort)
- run terminal -> `agent_finished {status:"stopped"}` for every non-final agent

Tests: `cd link && go test ./...`.

---

## 6. Hermes (HERMES owns)

Files: NEW `agent/gateway/platforms/api_server_subagents.py` (routes + handlers),
NEW `agent/tools/delegate_tool_pause.py` (pause gate), NEW tests
`agent/tests/gateway/test_api_server_subagents.py`, `agent/tests/tools/test_delegate_tool_pause.py`.
Minimal EDITS: `gateway/platforms/api_server.py` route table (`_http_route_table`, add the rows
below, same auth and profile prefix as `run_steer`); `gateway/platforms/api_server_runs.py`
`_make_run_event_callback` (forward `subagent.spawn_requested`, `subagent.tool`, `subagent.text`,
`subagent.update` with `subagent_id`, redacted like today; add `subagent_id` to
`approval.request`/`clarify.request` when raised inside a child); `agent/agent_runtime_helpers.py`
`_pre_tool_block_message` (one call into the pause gate, see below); `tools/delegate_tool_progress.py`
(include `subagent_id`, `tool_call_id`, `state` in the `subagent.tool` relay if missing).

Routes (all scoped to the run's owner exactly like `/v1/runs/{run_id}/steer`; the run's root
agent is `self._active_run_agents[run_id]`; a child belongs to the run iff
`_owns_subagent_record(record, root_agent)` in `delegate_tool_registry.py`):

| Route | Semantics | Reply |
|---|---|---|
| `GET /v1/runs/{run_id}/subagents` | registry entries owned by the run, live and recently finished | `{subagents:[{subagent_id, parent_id, depth, goal, model, role, status, started_at, tool_count, last_tool, accepting_steer, paused}], all_paused}` |
| `POST /v1/runs/{run_id}/subagents/{sid}/steer {input}` | `steer_subagent(sid, input)` (in-process contract): the text is appended at the child's next iteration boundary, the current tool is never cut. If paused, it is queued and delivered after resume. | `{status:"queued"|"rejected"}`; 404 unknown; 409 `agent_finished` |
| `POST .../{sid}/pause` | set the child's pause flag; the child blocks at its next tool call (pre-tool-call gate) and emits `subagent.update {status:"paused"}`. A tool already running finishes first. | 202; 409 `agent_finished` |
| `POST .../{sid}/resume` | clear the flag, wake the gate, emit `subagent.update {status:"running"}` | 202 |
| `POST .../{sid}/stop` | clear pause (so the gate wakes), then `interrupt_subagent(sid)`; ends with `subagent.complete {status:"interrupted"}` | 202; 409 `agent_finished` |
| `POST /v1/runs/{run_id}/subagents {goal, name?, role?, model?, context?, retry_of?}` | spawn a child of the run's root agent with the same builder `SubagentLifecycle.launch` uses (`_build_child_preserving_parent_tools`, routing via `_resolve_delegation_credentials`, model override). Emits the normal `subagent.start/.../complete` events with `user_spawned:true` and `retry_of`. When it finishes, its summary is fed to the root agent with `root.steer("[Synus] <name> finished: <summary>")` so the final answer can merge it; if the root no longer accepts steer, the summary only appears in the panel. `retry_of` must name a final child (409 `agent_running` otherwise); goal defaults to the old goal. Concurrency over `max_concurrent_children` -> 409 `limit`. | 202 `{subagent_id, goal, model, role, name}` |
| `POST /v1/runs/{run_id}/subagents/pause-all` / `resume-all` / `stop-all` | pause/resume/stop every non-final child of the run; pause-all also holds NEW spawns of this run (per-run flag, not the global `set_spawn_paused`) as `queued` until resume-all | 202 |
| run not live | – | 409 `{code:"not_running"}` |

Pause gate (`tools/delegate_tool_pause.py`):
```python
def set_paused(subagent_id: str, paused: bool) -> bool: ...
def is_paused(subagent_id: str) -> bool: ...
def wait_if_paused(agent, task_id: str) -> None:
    """Block (Event.wait in 0.5 s slices) while task_id is a paused subagent; return early on
    the agent's interrupt flag. Emits subagent.update paused/running once per transition."""
```
Called at the top of `_pre_tool_block_message` with `effective_task_id` (children run tools with
`task_id == subagent_id`, see `get_subagent_attribution`). Never blocks the root agent or a
non-subagent task id. Paused time does not count toward the child timeout if that is cheap to do;
otherwise note it.

Tests: `<dev>\.venvs\synus-agent\Scripts\python -m pytest -q tests/gateway/test_api_server_subagents.py tests/tools/test_delegate_tool_pause.py` in `agent/`.

---

## 7. Web data (WEB-DATA owns)

Files: `web-panel/src/lib/api/types.ts` (append only, section 1.1), `web-panel/src/lib/api/index.ts`
(the `api` object lives here, not client.ts: append methods), `web-panel/src/lib/api/mock.ts`
(one register line + one trigger line), NEW `web-panel/src/lib/api/mock/agents.ts`, NEW
`web-panel/src/lib/state/agents.svelte.ts` (+ `agents.test.ts`), `web-panel/src/lib/state/live.svelte.ts`
(only: forward `agent_*` and `subagent_delta` events to `agents.apply(ev)`, add `agent_id` to
`ApprovalRow`, clear `agents` in `reset()`).

`api` additions (exact names):
```ts
agents: (taskId: string) => request<AgentsList>(`/api/tasks/${taskId}/agents`),
spawnAgent: (taskId: string, b: SpawnAgentBody) => request<{ agent: SubAgent }>(`/api/tasks/${taskId}/agents`, { method: 'POST', body: b }),
messageAgent: (taskId: string, agentId: string, text: string) => request<{ status: 'queued' | 'rejected' }>(`/api/tasks/${taskId}/agents/${agentId}/message`, { method: 'POST', body: { text } }),
pauseAgent / resumeAgent / stopAgent: (taskId: string, agentId: string) => request<void>(`.../${agentId}/pause|resume|stop`, { method: 'POST', body: {} }),
retryAgent: (taskId: string, agentId: string, b: RetryAgentBody) => request<{ agent: SubAgent }>(`.../${agentId}/retry`, { method: 'POST', body: b }),
pauseAllAgents / resumeAllAgents / stopAllAgents: (taskId: string) => request<void>(`/api/tasks/${taskId}/agents/pause-all|resume-all|stop-all`, { method: 'POST', body: {} }),
```
(ids go through `encodeURIComponent`.)

State API (`$lib/state/agents.svelte.ts`), the only thing WEB-UI and INTEGRATION import:
```ts
export type AgentFilter = 'all' | 'active' | 'needs_you' | 'done' | 'failed';

class AgentsState {
	/** task_id -> agents in spawn order (includes kind:'task' rows derived from live.tasks) */
	byTask: Record<string, SubAgent[]>;          // $state
	/** task_id -> pause-all in force */
	allPaused: Record<string, boolean>;          // $state
	/** "taskId/agentId" or "taskId/*" -> action in flight (button spinners) */
	busy: Record<string, string>;                // $state
	/** task_id -> false when GET said supported:false */
	supported: Record<string, boolean>;          // $state

	list(taskId: string, filter?: AgentFilter): SubAgent[];
	get(taskId: string, agentId: string): SubAgent | undefined;
	summary(taskId: string): AgentsSummary;
	/** agents with status "waiting", across one task */
	needsUser(taskId: string): SubAgent[];
	/** tasks of a thread that have agents, newest first */
	tasksWithAgents(threadId: string): string[];
	/** the pending approval/clarify row of an agent (from live.approvals) */
	approvalFor(taskId: string, agentId: string): ApprovalRow | undefined;

	load(taskId: string): Promise<void>;        // GET, merged with what events already gave
	apply(ev: StoredEvent): void;               // called by live.apply
	reset(): void;

	// controls: optimistic busy flag, toast on error (errMessage), never throw
	message(taskId: string, agentId: string, text: string): Promise<boolean>;
	pause(taskId: string, agentId: string): Promise<boolean>;
	resume(taskId: string, agentId: string): Promise<boolean>;
	stop(taskId: string, agentId: string): Promise<boolean>;   // kind:'task' -> api.stopTask(agentId)
	retry(taskId: string, agentId: string, b?: RetryAgentBody): Promise<SubAgent | null>;
	spawn(taskId: string, b: SpawnAgentBody): Promise<SubAgent | null>;
	pauseAll(taskId: string): Promise<boolean>;
	resumeAll(taskId: string): Promise<boolean>;
	stopAll(taskId: string): Promise<boolean>;
	answer(taskId: string, approvalId: string, choice: ApprovalChoice | 'deny'): Promise<boolean>; // api.respond
}
export const agents: AgentsState;

/** panel UI state shared by INTEGRATION (opens it) and WEB-UI (renders it) */
class AgentsPanelState {
	open: boolean;            // $state
	taskId: string | null;    // $state
	selectedId: string | null;// $state (null = grid/list view)
	full: boolean;            // $state (full-screen view, mirrors ?agents=1)
	filter: AgentFilter;      // $state
	show(taskId: string, agentId?: string | null): void;
	select(agentId: string | null): void;
	close(): void;
	setFull(on: boolean): void;
}
export const agentsPanel: AgentsPanelState;
```
Rules: event order is the sync order; `agent_updated` for an unknown agent creates a minimal row;
steps upsert by `step_id` (cap 200), output cap 64 KB, log lines cap 500. `kind:'task'` rows:
one per `live.tasks` entry with `parent_task_id === taskId`, `name` = task title, status from the
task (`queued|running|waiting|done|failed|stopped`), `steps` from `live.steps[child.id]`, `can: ['stop']` while open.

Mock (`npm run dev:mock`): `mock/agents.ts` exports
`registerAgentsMock(ctx: { route, json, fail, emit, wait })` (routes of section 3, in-memory) and
`runAgentsDemo(ctx, uid, task, threadId)`; mock.ts calls it when the user's message matches
`/\bseo\b/i` (keyword trigger: do not branch on `mode`). Demo: "Do the SEO for abc.com" -> 10
agents ("Crawl & site map", "Technical audit (Core Web Vitals)", "Keyword research", "Competitor
gap analysis", "On-page: titles & meta", "Content briefs", "Internal linking plan", "Schema markup",
"Backlink audit", "Local SEO & GBP"), staggered starts (2 queued until slots free), realistic tool
steps (`web_fetch`, `terminal: lighthouse`, `browser`), tokens/cost ticking, one agent hits an
approval ("Submit sitemap to Search Console?") -> `waiting`, one fails (timeout) and can be retried,
files written (`seo/keywords.csv`, `seo/audit.md`), and a final merged assistant message.
Test hook: `window.__synusMockAgents` (list of control calls received).

Tests: `npx vitest run src/lib/state/agents.test.ts`.

---

## 8. Web UI (WEB-UI owns, all NEW under `web-panel/src/lib/components/agents/`)

Use existing tokens and components (Button, Icon, Dot, Badge, Modal, Menu, Textarea, Select,
Spinner, ApprovalCard). Calm, dark-first; status colours via `Dot` states (running, done, error)
plus Badge for paused/waiting. Every control reads `agent.can`; disabled controls stay visible with
a title explaining why. No component calls `api` directly: only `agents.*` / `agentsPanel.*`.

| Component | Props | Shows |
|---|---|---|
| `AgentsChip.svelte` | `{ taskId: string }` | "10 agents · 6 running · 1 needs you" pill; renders nothing when 0 agents; click -> `agentsPanel.show(taskId)`; amber dot when `needsUser` > 0 |
| `AgentsPanel.svelte` | `{ taskId: string; layout: 'side' \| 'sheet' \| 'full'; onclose: () => void }` | header (summary counts, tokens, cost, Pause all / Resume all / Stop all, Spawn, full-screen toggle), filter tabs (`AgentFilter`), grid of AgentCard (full) or list (side/sheet); selecting opens AgentDetail; MergedSummary at the bottom when the task is final |
| `AgentCard.svelte` | `{ agent: SubAgent; selected?: boolean; onselect: () => void }` | name, goal (2 lines), status dot/badge, current step, elapsed, tokens/cost, "needs you" marker; compact controls via AgentControls `compact` |
| `AgentDetail.svelte` | `{ taskId: string; agentId: string; onback: () => void }` | goal, model, timings, tabs: Steps (timeline like TaskBlock), Output (streamed `output`, monospace), Log (`AgentLogLine`s incl. user messages), Files; pending approval rendered with `ApprovalCard` -> `agents.answer`; message box at the bottom -> `agents.message` |
| `AgentControls.svelte` | `{ taskId: string; agent: SubAgent; compact?: boolean }` | Message, Pause/Resume, Stop (confirm), Retry (opens SpawnAgentModal in retry mode) |
| `SpawnAgentModal.svelte` | `{ taskId: string; retryOf?: SubAgent \| null; open: boolean; onclose: () => void }` | goal textarea (prefilled on retry), optional name, model select (free text + the task's model as default), context; submit -> `agents.spawn` / `agents.retry` |
| `MergedSummary.svelte` | `{ taskId: string }` | the task's final assistant message (from chat messages with `task_id`) plus a per-agent table: name, status, one-line summary, files; failed/stopped rows offer Retry while the task is open |

Accessibility: panel is a labelled region; status changes announced politely (reuse the
TaskAnnouncer pattern, one sentence per status change, never per token); all controls keyboard
reachable; sheet traps focus like Modal.

Tests (optional but welcome): `npx vitest run src/lib/components/agents/*.test.ts`.

---

## 9. Integration (INTEGRATION owns)

Files: `web-panel/src/routes/(app)/chat/[id]/+page.svelte`, `web-panel/src/lib/components/TaskBlock.svelte`,
`web-panel/src/lib/components/SubAgentCard.svelte`, `web-panel/src/lib/components/PlanLanes.svelte`.
- TaskBlock: show `<AgentsChip taskId>` in the task header; when the task has agents from the new
  state, render compact AgentCards (first 4 + "Show all N") instead of the legacy SubAgentCard list.
- SubAgentCard: keep for PlanLanes; add an optional `onopen` prop so a click can open the panel.
- Chat page: desktop (>= lg) right side panel `layout="side"` (same slot pattern as PreviewPanel /
  FilesPanel; PreviewPanel wins if both requested); mobile bottom sheet `layout="sheet"`;
  `?agents=1` (optionally `&agent=<id>`) = full-screen `layout="full"`, synced both ways with
  `agentsPanel.full` / `selectedId` via `goto(..., { replaceState: true, keepFocus: true, noScroll: true })`.
- Auto-open: first time a task in this thread reaches 3+ agents, open the side panel on desktop only.
- Needs-you notice: when `agents.needsUser(taskId)` grows, `toast` once per agent ("Agent 4 needs
  you: Submit sitemap?") with an Open action; if `Notification.permission === 'granted'` and the tab
  is hidden, also a browser notification. Never request permission from here.
- Call `agents.load(taskId)` when a task with agents first appears and on panel open.
- Do not change how `mode` is chosen or sent.

Cloud path: `cloudagent` has no subagents, so cloud tasks never show the chip (GET says
`supported:false`). Fleet child tasks (`parent_task_id`) appear as `kind:'task'` rows for any runtime.

---

## 10. Ownership summary

| Owner | Creates | Edits (minimal) |
|---|---|---|
| HUB | `engine-go/internal/wire/agents.go`, `engine-go/internal/linkhub/agents.go` (+`agents_test.go`), `engine-go/internal/httpapi/agents.go`, `agents_test.go` | `linkhub/events.go` (relay case), `httpapi/api.go` (`s.registerAgents(mux)`) |
| LINK | `link/internal/link/agents.go`, `agents_test.go`, `link/internal/hermes/subagents.go` (+test) | `runner.go` (mapEvent hook), `handlers.go` (dispatch), caps list |
| HERMES | `agent/gateway/platforms/api_server_subagents.py`, `agent/tools/delegate_tool_pause.py`, tests | `api_server.py` (route rows), `api_server_runs.py` (event forwarding), `agent_runtime_helpers.py` (gate call), `delegate_tool_progress.py` (ids on tool relay) |
| WEB-DATA | `state/agents.svelte.ts`, `state/agents.test.ts`, `api/mock/agents.ts` | `api/types.ts` (append), `api/index.ts` (append), `api/mock.ts` (2 lines), `state/live.svelte.ts` (forward + `agent_id`) |
| WEB-UI | `components/agents/*.svelte` (7 components above) | none |
| INTEGRATION | – | chat `+page.svelte`, `TaskBlock.svelte`, `SubAgentCard.svelte`, `PlanLanes.svelte` |

Until WEB-DATA lands, WEB-UI codes against the types and the state API above verbatim (a local
stub is fine in a test, never in `src/lib/state`).

## 11. Not in v1 (do not build, say so in the UI where relevant)

- Spawning or retrying after the task finished (409 `task_finished`; UI offers a new message instead).
- Pausing the root agent ("maya" itself); use task Stop.
- Persisting agent snapshots in the hub database (sync log replay covers reloads).
- Subagents for cloud (no server) tasks.
- Per-agent cost when the provider reports none (`cost_usd` absent, UI shows tokens only).

---

## 12. v2 additions (2026-11-21)

The binding contract for this round is `docs/autonomy-contract.md`; this file stays valid. Changes that touch agents:

- **Step result.** `AgentStep` keeps `detail` (the tool arguments, set at start) and gains
  `result?: string`: a preview of the tool output, set when the step ends, at most 2 KB. The web
  shows key findings first (`prefs.detail: 'key'|'all'`, default `'key'`); raw steps stay one click away.
- **Files written are visible live.** Every `write_file`/`patch`/`create_file` step adds
  `{path, action:"written"}` through `agent_updated {files}` while the helper runs. When the helper
  finishes, its files are uploaded to the hub so they carry `file_id` (file events carry `agent_id`).
  Hermes now fills `files_written` correctly.
- **Follow-up after finish.** The v1 limit "no spawning or retrying after the task finished" (section 11)
  is lifted for messages: `POST /api/tasks/{id}/agents/{aid}/followup` with
  `{text, name, goal, summary, files:[path]}` returns 202 `{task_id}` and starts a new run on the same
  thread whose run frame carries `followup:{agent_id, name, goal, summary, files}`. The agent picks the
  helper's work back up with that context. Use `/message` while the helper runs, `/followup` after it
  finished. Errors: 409 `not_supported` (no helpers), 409 `node_offline`, 504 `node_timeout`, 502 `node_error`.
- **More helpers in parallel.** `delegation.max_concurrent_children` defaults to 16 and is settable
  1..32 through the agent config allowlist. The `limit` error still applies above it.
- **Bypass.** With the chat's Bypass switch on (`PUT /api/threads/{id}/settings {bypass:true}`) helpers
  are auto-approved too (`subagent_auto_approve`), so `pending_approval` is normally absent. Deny
  globs and catastrophic commands are still refused.
- **Auto roster.** On `auto` chats the run frame carries `models` (strong/fast/cheap); helpers may get a
  different model per task, shown in `subagent.model`.
