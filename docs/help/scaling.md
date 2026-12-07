# How many agents can I run?

Short answer: a lot. Each server runs many tasks at once, each task can use many helpers, and more servers means more of everything. If you send more work than fits, it waits in line. Nothing fails because a server is busy.

## Per server

- **Tasks at once:** about 4 per GB of server memory, at least 8 and at most 64. A 2 GB server runs 8, a 4 GB server 16, a 16 GB server 64.
- **Helpers:** each task can run up to 16 helpers at the same time, and a helper can start its own helpers.
- If a single job uses too much memory, the server slows it down instead of crashing.

## More servers, more agents

Every server you connect adds its own slots. When you start a new chat on **Auto**, Synus picks the server with the most free room. For a big job the agent can also split the work across your servers by itself, and use helpers on each one.

## When everything is busy: "Waiting for a free slot"

If a server is full, the new task does not fail. It shows **Waiting for a free slot on <server>** and starts by itself as soon as another task finishes there (Synus also checks every 15 seconds). A task that waits more than 6 hours is stopped with a clear message, so you can try again later or add a server.

Tasks start in the order you sent them.

## Projects

A project can run several tasks at once, one per chat. By default up to 4 chats of a project work at the same time; you can set this from 1 to 32 in the project settings. Inside one chat, tasks still run one at a time: a new message while one runs steers it or waits its turn. A project stays on its server.

Sub-tasks handed to other servers: up to 64 open at once per task, and up to 4 levels deep.

## The Fleet page

Open **Fleet** to see every task and helper that is working, waiting or needs you, across all your servers and projects. Group it by server (each server shows a bar like `12/24 runs · 40 helpers`) or by project, and filter by **Needs you**, **Working**, **Queued** or **Done**. Click a row to open its chat or helper.

## Daily model limit with Synus's key

If your servers use a model key provided by the Synus operator (not your own key), the hosted service may apply a limit (50,000 model calls per day per account on the default setup). Operators can change this. The count is kept across restarts and resets each day (UTC). With your own model keys this limit does not apply; your provider's own limits do.

## For self-hosters

These limits can be changed with environment variables:

| Variable | What it sets | Default |
|---|---|---|
| `SYNUS_MAX_ACTIVE_CHILDREN` | Open sub-tasks per task (hub) | 64 |
| `SYNUS_MAX_DELEGATION_DEPTH` | How deep sub-tasks can go (hub) | 4 |
| `SYNUS_MAX_HELPERS_PER_TASK` | Helpers one task can have (server link) | 256 |
| `SYNUS_NODE_LLM_DAILY_BUDGET` | Model calls per account per day through the hub key | 50,000 |
| `SYNUS_PG_MAX_CONNS` | Hub database connections (4 to 256) | 32 |

Technical details: see `docs/SYNUS-API.md`, section "Scale (v1.1)".
