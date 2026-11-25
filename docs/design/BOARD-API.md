# Phase 6 API: board, work log, daily brief, Inbox

Shared contract for the hub (`engine-go/internal/httpapi/board.go`, `worklog.go`,
`inbox.go`, `digest.go`), the web client/mock (`web-panel/src/lib/api/board.ts`,
`api/mock/board.ts`) and the synus agent plugin. Go types:
`engine-go/internal/contracts/board.go`. Errors use the usual
`{"error": {"code": "...", "message": "..."}}` shape (writeErrCode). Times are unix seconds.

## Board

A board belongs to a project (workspace) or a bot: `board_id` is a project id
or a bot id. The hub checks the caller owns that project or bot (404
`not_found` otherwise).

```jsonc
// BoardItem
{
  "id": "bi_…", "board_id": "prj_… | bot_…", "title": "Write the launch post",
  "status": "todo | in_progress | blocked | done",
  "assignee_bot_id": "" ,          // "" = unassigned
  "blocked_reason": "",            // set while blocked
  "ref": "",                       // optional task id / thread id / path / URL
  "sort": 3, "created_at": 1790000000, "updated_at": 1790000000
}
```

| Method | Path | Body / query | Answer |
|---|---|---|---|
| GET | `/api/boards/{board_id}/items` | `?status=&assignee=` | `{board: {id, kind: "project"\|"bot", name}, items: BoardItem[]}` |
| POST | `/api/boards/{board_id}/items` | `{title, status?, assignee_bot_id?, blocked_reason?, ref?}` | `201 {item}` |
| PATCH | `/api/board-items/{id}` | any of `{title, status, assignee_bot_id, blocked_reason, ref, sort}` | `{item}` |
| POST | `/api/board-items/{id}/move` | `{status, sort?, blocked_reason?}` | `{item}` |
| DELETE | `/api/board-items/{id}` | | `204` |

Validation: title 1..200 chars (`invalid_title`), unknown status
(`invalid_status`), `assignee_bot_id` must be one of the user's bots
(`invalid_assignee`), moving to `blocked` needs a non-empty `blocked_reason`
(`reason_required`), 5000 items per user (`board_full`, 409).

Sync events (per user, no thread): `board_item` `{item}` on create/update/move,
`board_item_deleted` `{id, board_id}`.

**Blocked:** when an item enters `blocked` the hub
1. saves a system message (`role: "system"`, `author_kind: "system"`) in the
   board owner's chat — the bot's DM for a bot board; for a project board the
   assignee bot's DM, else the default bot's DM — text
   `Blocked: <title> — <reason>`; the web shows it as a `SystemLine`;
2. emits `board_blocked` `{item, thread_id}` — the "needs you" notification;
   the item stays in `GET /api/inbox` until it leaves Blocked.

## Node routes (agents on servers)

Auth: the run's model token (same as `/api/node/memory/*`: scoped token or the
node token + `X-Synus-Task-Id`). The task's bot is the default board
(`board` omitted = the running task's bot board; a project task may pass its
`project_id`). Same validation as above; the actor is the task's bot.

| Method | Path | Body | Answer |
|---|---|---|---|
| GET | `/api/node/board?board=&status=` | | `{board_id, items}` |
| POST | `/api/node/board` | `{board?, title, status?, assignee?, ref?}` | `{item}` |
| POST | `/api/node/board/{id}/move` | `{status, reason?}` | `{item}` |

Plugin tools (`agent/overlay/plugins/synus`): `board_list`, `board_add`,
`board_move`.

## Work log

`GET /api/bots/{id}/worklog?before=&limit=` (limit ≤ 100, default 50) →
`{entries: WorkLogEntry[], next_before: number|null}` newest first.

```jsonc
// WorkLogEntry
{ "id": "task:… | routine_run:… | link:… | board:…",
  "kind": "task | routine_run | bot_link | board",
  "origin": "user | routine | bot | trigger | delegate",  // tasks
  "title": "…", "status": "done | failed | …", "summary": "…",
  "at": 1790000000, "thread_id": "", "task_id": "" }
```

Sources, each optional (skipped when the table/store does not exist yet):
tasks of the bot (by `bot_id`, labelled by `origin`), routine runs (Phase 2),
bot-to-bot links (Phase 3), board moves of items assigned to the bot.

## Daily brief

`GET /api/brief` → `{since, generated_at, quiet, sections: {happened: Item[],
needs_you: Item[], blocked: Item[]}}`, `Item = {kind, title, text, bot_id,
thread_id?, task_id?, item_id?, at}`. `quiet` is true when all three are empty.

`GET /api/me/brief-settings` → `BriefSettings`; `PUT` same body
`{enabled, time: "HH:MM", tz}` (`invalid_time`, `invalid_tz`).

Delivery: the hub scheduler checks every few minutes; at the user's local time
it builds the brief since `last_sent_at`, and if not quiet saves it as a bot
message from the default bot in its DM (the message content is markdown; the
web renders a `brief` message as `BriefCard`). Quiet → nothing is sent, only
`last_sent_at` moves. The per-chat `GET /api/threads/{id}/digest` is unchanged.

## Inbox

`GET /api/inbox` → `{items: InboxItem[], counts: {approvals, blocked, failed, results}}`

```jsonc
// InboxItem, newest first
{ "id": "approval:… | blocked:… | failed:… | result:…",
  "kind": "approval | blocked | failed_run | routine_result",
  "title": "…", "text": "…", "bot_id": "", "thread_id": "", "task_id": "",
  "item_id": "", "at": 1790000000 }
```

Approvals waiting = tasks in `waiting`; blocked = board items in `blocked`;
failed runs = top-level tasks failed in the last 7 days; routine results worth
reading = finished `origin: routine` tasks in the last 7 days with a summary
(Phase 2 may refine; optional when no routine data).

## As built (hub, Phase 6) — differences from the above

1. `POST /api/node/board` without `assignee` assigns the item to the running task's bot.
   A project board on node routes must be the task's own project (403 otherwise).
   Node routes accept a task that is running/waiting or finished `done` within 2 minutes;
   rate limit 120/min per server, 300/min per user.
2. Brief sections hold only what is new since `since` / `last_sent_at`: tasks finished or
   failed, tasks that started waiting, board items moved to done or blocked. Older open items
   stay in the Inbox, so the brief does not repeat them daily. The first brief covers 24 hours.
3. `needs_you` in the brief = waiting tasks + failed top-level runs.
4. Inbox `blocked` rows carry no `thread_id`; `bot_id` is the board's owner bot.
5. A move that fails validation answers `invalid_status`.
6. The delivered brief message is markdown starting with `**Your daily brief**`; the web
   detects that prefix to render `BriefCard` (no separate marker yet).
7. Board items are not deleted yet when their project or bot is deleted
   (`BoardStore.DeleteBoard` exists; wire it in a later pass).
8. Work log: later phases implement `WorklogRoutineRuns` / `WorklogBotLinks` on the store
   (see `httpapi/worklog.go`), returning `[]WorklogRow`; until then those sources are skipped.
   `next_before` is exclusive (entries in the same second at a page edge can be skipped).
