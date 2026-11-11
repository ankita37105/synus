# Workflow: multi-server heavy build

**Purpose:** run a heavy, independent job (large build, APK/Gradle, full test matrix, media batch, bulk crawl) on another of the user's servers with `synus-delegate`, while this server stays responsive.
**Skills:** multi-server-delegation, plan-and-execute, android-apk-build / testing / video-edit-with-ffmpeg (whichever matches the job), progress-reporting.
**Trigger:** on demand, or when a step in another workflow is too heavy for this server.

## Inputs
The job and its deliverable; a repository URL and commit (or a spec) the other server can reach; build or test commands; resource needs (RAM, disk, time); where the user wants the result. Your task id is in the run header.

## Steps
1. **Decide**: check the run header for other servers and their status. If there is only one, or the others are offline, run it here as a background job (`nohup ... > ~/synus/logs/<slug>-build.log`). Check local capacity: `free -m`, `df -h ~`, `nproc`.
2. **Prerequisites**: the child has none of your files. Push or point to the repository and commit the user already uses; put small inputs (config, commands) in the brief. Never copy project files between servers by hand.
3. **Brief**: self-contained goal, repo URL and commit, exact commands, expected artifacts, pass/fail definition, constraints (time limit, no secrets, no pushes to production), and the summary format wanted (versions, test counts, artifact names, sizes, sha256, URLs).
4. **Delegate**: `synus-delegate --task <your task id> "<brief>"` (or `--target <server id>` for a specific server; `-` to pipe a long brief). Note the child id in `NOTES.md`. For a matrix, delegate several independent children, one per server or shard.
5. **Meanwhile**: do the work that stays here (docs, review, other slices). Do not edit the project's files in a way the child needs.
6. **Collect**: `synus-delegate wait --timeout 30m <child id>`. Exit code 3 means the child did not finish done; read the summary, fix the brief, retry once, then report. If the wait times out, the child is still running; wait again or report.
7. **Verify**: the summary is a trimmed report, not proof. Check what matters: artifact checksum or URL, the test count, a rerun of the failing test locally.
8. **Integrate**: record results in NOTES.md and continue the parent workflow.

## Checkpoints (stop and ask)
- Before delegating anything that needs credentials (give a vault label only, and only with the user's go-ahead) or touches production.
- Before delegating work that spends money (paid cloud builders, paid APIs).
- Before re-running a failed heavy job more than once.
- If delegation is unavailable and the local server is too small: tell the user rather than risking the VPS with an out-of-memory run.

## Definition of done
Child finished with status done; artifacts or results independently verified; the server used, the brief and the outcome recorded; nothing left running that you started.

## Report
Result first; which server and child id; what was asked, what came back, what you verified yourself; time taken; failures or retries; follow-ups.
