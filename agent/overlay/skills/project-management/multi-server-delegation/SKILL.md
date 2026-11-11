---
name: multi-server-delegation
description: "Hand independent sub-tasks (heavy builds, test runs, research) to the user's other servers with synus-delegate, wait for their summaries, and integrate the results without moving project files."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [delegation, multi-server, orchestration, builds, parallel]
    related_skills: [plan-and-execute, progress-reporting]
---

# Multi-server delegation

The user can connect several servers. A project lives on one of them; the others can take independent sub-tasks. Memory is shared, files are not.

## When to delegate
- This server is busy or short on CPU, RAM or disk and the sub-task is heavy: a long build, a large test matrix, video or image processing, bulk crawling.
- The work is self-contained: it needs only what you can write in the goal (a repository URL, a spec, inputs the user already hosts) and produces something you can describe in text.
- Several such pieces can run in parallel on different servers.

## When not to
- The work edits the project's files. The project is pinned to this server so two servers never edit the same files; do it here.
- It needs the user, credentials, or this server's local state.
- It is small. Starting a task on another server costs more than doing it.

## Procedure
1. Check the server list in your run header. If there is only one server, or the others are offline, do the work yourself.
2. Write a self-contained brief: goal, inputs (URLs, repository and commit), exact deliverable, constraints, and what the summary must contain (paths, versions, pass or fail counts, URLs). The other server has none of your context or files.
3. Delegate:
   ```
   synus-delegate --task <your task id> "<brief>"      # prints the child task id
   synus-delegate --target <server id> "<brief>"          # pick a specific server
   synus-delegate --project <slug> "<brief>"              # only if that project is pinned to the target
   ```
   Use your task id from the run header. `--target auto` (default) lets Synus choose the least loaded server. Long briefs can be piped: `synus-delegate - < brief.txt`.
4. Keep working on your own part, then collect results:
   ```
   synus-delegate wait <child id>                          # blocks; prints "status: done" and the summary
   synus-delegate wait --timeout 30m <child id>
   ```
   Exit code 3 means the child did not finish with status done. If a wait times out the child is still running; wait again.
5. Read each summary critically. It is a trimmed report (about 2 KB), not proof. Spot-check what matters (run the test, open the URL) before telling the user it is done.

## Rules
- Never move project files between servers by hand. Do not scp, rsync, or invent git remotes to shuttle them. If the child needs inputs, use a repository or URL the user already has, or put the small inputs in the brief.
- Never put secrets in a brief. Name the vault label and let the other server read it from its own vault.
- Do not delegate recursively without a reason; one level is normal.
- If delegation fails (`no_server_available`, hub offline), say so in your report and continue on this server when you can.
- Report delegated work in your final summary: which server, what was asked, what came back, what you verified.
