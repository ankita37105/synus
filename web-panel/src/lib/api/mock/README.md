# Mock hub (`VITE_MOCK=1`)

An in-browser fake Synus hub. It drives `npm run dev:mock`, every Playwright spec
(`vite dev --mode mock`) and some unit tests. `../client.ts` lazy-loads `../mock.ts`, which
re-exports `mockFetch` and `MockSocket` from `./index.ts`. The e2e specs check the exact
strings, ids, timings and seed data here, so treat them as part of the contract.

## Module map

| File | What it holds |
| --- | --- |
| `index.ts` | Builds the route table (calls each `register*` in a fixed order), `mockFetch` (auth, CSRF, dispatch), installs the test hooks |
| `state.ts` | **Leaf module.** Persisted store `S` + `save()` (localStorage `synus.mock.state`), `emit()` and the event bus, `json` / `fail` / `strip` / `mine` / `node` / `rid` / `sleep`, memory-only stores (`ctxs`, `inboxes`, `fileData`, `hubKeys`, `hubModelLists`) and `svc`, the handles to the sub-mocks |
| `router.ts` | `Handler` / `Route` types, `routes`, `route()` |
| `socket.ts` | `MockSocket` (sync WebSocket: replays missed events, then pushes live ones) |
| `auth.ts` | PBKDF2 passwords, the session cookie, `authenticate()`, health / register / login / logout / me, `GET/PUT /api/agent` (agent name and avatar) |
| `account.ts` | Sessions (devices), password change, account delete, `GET /api/announcements` |
| `admin.ts` | Admin stats / users / suspend / announcements, and hub releases (rollback, pin, staged rollout) |
| `servers.ts` | `/api/nodes` core (SSH connect, host-key confirm, join token, scripted install, update, delete), node keys (`keysFor`), `nodeOut`, readiness (`nodeNotReady`), the "auto" pick (`bestNode`) |
| `secrets.ts` | Sealed secrets (opens and checks the v1 envelope with the mock node key), keys stored on Synus, the key test, and registers `GET /api/models` |
| `models.ts` | Providers, API styles, fake model lists, `badKey` / `isHub`, the `GET /api/models` handler |
| `projects.ts` | Projects CRUD and `projectBusy` |
| `threads.ts` | Chats and messages. A send picks the server or cloud, returns 409 when no server is ready, steers a running task and starts the run |
| `run.ts` | Scripted runs on a server: approval / clarify flows, the Gmail flow, Tetris build, delegation, subagents, answers to mid-run messages |
| `cloudRun.ts` | Cloud runs (web search, fetch, created files, html page) |
| `tasks.ts` | `/api/tasks` list, stop and respond |
| `files.ts` | File upload, list, download and delete; `mockPng` |
| `connectors.ts` | Google / GitHub fake OAuth, MCP servers, catalog (`connectors-catalog/catalog.json` via `import.meta.glob`), read-only, audit and private mode |
| `routines.ts` | Phase 2: routines per bot (seeded for the default bot `bot_main`), test runs, webhook triggers (token shown once), usage, move-to-routine, bot DM system lines (`meta`); hooks `botMakesRoutine()`, `routines()` |
| `schedules.ts` | Schedules and approval rules |
| `submocks.ts` | Connects the self-contained sub-mocks below to the store and sets `svc.missions` / `svc.agents` / `svc.pools` |
| `testHooks.ts` | `window.__synusMock` for the e2e specs |
| `settings.ts`, `nodes.ts`, `fleet.ts`, `fleetView.ts`, `missions.ts`, `agents.ts`, `agent.ts`, `memory.ts`, `pools.ts` | Self-contained sub-mocks. Each exports `registerXMock(ctx)`, which receives `route` / `json` / `fail` and accessors, so unit tests can drive them without the rest of the mock (`agents.test.ts`, `missions.test.ts`) |

Import rules:
- Every module may import `state.ts` and `router.ts`. Neither imports another module at run time (`state.ts` has type-only imports).
- Never register routes at import time. Export a `register*()` function and call it from `index.ts`.
- Cross-domain calls that happen at run time go through exported functions (for example `projectBusy` or `runTask`) or `svc`. Only read `svc` inside handlers and runs: it is filled while the route table is built.

## How routing works

`route(method, path, auth, handler)` adds `^path$` as a RegExp to `routes`. `mockFetch` waits
60-180 ms to simulate latency, reads the session from the `synus_session` cookie, then tries
the routes in registration order. The first route whose method and regex match handles the
request. On an `auth` route it also returns 401 when nobody is logged in, 403
`account_suspended` for a suspended account, and 403 `csrf_rejected` when a mutation has no
`x-synus-csrf: 1` header. Each handler gets `{ uid, sid, body, form?, m, q }`, where `m` holds
the regex captures and `q` the query string. If nothing matches, it returns 404 `not_found`.

**Order matters** when two patterns can match the same path. A good example is a literal
segment like `/api/connectors/audit` next to `/api/connectors/([^/]+)/...`. Register literal
paths before the generic `([^/]+)` ones. `index.ts` keeps the original order of the
single-file mock.

Events: call `emit(uid, kind, payload, threadId?)`. It persists `seq`, records when a task
finished (`finishSeq`) and pushes to open `MockSocket`s.

## Adding a domain (Phase 1: `bots.ts`, `routines.ts`, `channels.ts`, `templates.ts`)

1. **State.** If it must survive a reload, add a field to `MockState` in `state.ts`, add an
   empty default to `load()`'s fresh state, and add an `s.x ??= …` line for older saved state.
   Bump `STATE_VERSION` only if old state can't be upgraded (bumping wipes every saved account).
   Data that only lives in memory stays inside the module.
2. **Module.** Create `mock/bots.ts`:
   ```ts
   import { S, save, rid, emit, json, fail, strip, mine, type Owned } from './state';
   import { route } from './router';
   export function registerBotRoutes() {
   	route('GET', '/api/bots', true, ({ uid }) => json(200, { bots: mine(S.bots, uid).map(strip) }));
   }
   ```
   Alternatively, follow the sub-mock pattern (`registerXMock(ctx)` with injected `route` / `json` /
   `fail` / accessors). Use it when unit tests should run the domain on its own, and wire it in
   `submocks.ts`.
3. **Register.** Call `registerBotRoutes()` from `index.ts`, before any route whose pattern could
   swallow its paths.
4. **Test hooks.** If e2e specs need to seed or inspect the new domain, add helpers in
   `testHooks.ts`.
5. **Account delete.** If the data is per user, also drop it in `DELETE /api/account` (`account.ts`).
