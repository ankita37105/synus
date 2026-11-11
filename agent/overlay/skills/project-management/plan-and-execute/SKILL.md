---
name: plan-and-execute
description: "Turn a big, vague goal into a plan, run it in parallel with subagents, track progress in files, and deliver a verified result."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux, macos]
metadata:
  hermes:
    tags: [planning, project-management, delegation, subagents, orchestration]
    related_skills: [progress-reporting, web-research-report, fullstack-webapp]
---

# Plan and execute big goals

## 1. Define done
Write `~/synus/projects/<slug>/PLAN.md`: goal in one sentence, success criteria (testable: "site live at URL returning 200 with 5 pages", "report with 20 verified sources"), constraints (budget, deadline, tools, things not allowed), assumptions, and what needs the user (credentials, decisions, approvals). Ask only blocking questions, in one message.

## 2. Decompose
Break into tasks of 15-90 minutes each with: id, objective, inputs, output file/path, acceptance check, dependencies, owner (me or subagent), risk. Mark which are parallelizable. Put the critical path first. Add a final integration + verification task and a user-facing summary task.
```
| id | task | depends | owner | output | check | status |
```
Keep status in `PLAN.md` (todo / doing / done / blocked) and update it as you go; it is your memory across restarts.

## 3. Execute
- Do dependency-free tasks in parallel with `delegate_task`; give each subagent a self-contained brief (goal, inputs, exact output path and format, constraints, the acceptance check, "return a short summary and list of files"). Never give them credentials, only labels plus the vault rules.
- Run risky or irreversible steps yourself, after approval where the permission rules require it.
- Long steps: background + log (see SYNUS.md section 3); poll, do not block.
- After each task, verify the output against its acceptance check yourself (open the file, run the test, hit the URL). Failed check: fix or reassign with the failure details. Cap retries at 2, then escalate or replan.
- Keep a `DECISIONS.md` for choices that were not obvious (what, why, alternatives).

## 4. Replan when reality changes
New information, blocked dependency, or cost overrun: update the plan, say what changed and why in the next progress note. Do not silently shrink scope; if success criteria cannot be met, tell the user early with options.

## 5. Integrate and verify
Assemble pieces, run end-to-end checks against the success criteria from step 1, fix gaps. Check that nothing from subagents is unverified, nothing is left running that should not be, and no secrets landed in files.

## 6. Deliver
Final report (see `progress-reporting`): outcome vs criteria (pass/fail each), locations (paths, URLs), how to use/run, what is left, costs/time, risks, and the next recommended step. Save learnings as a skill if the procedure is reusable.

## Limits
Do not spawn more subagents than useful (about 3-5 at once); do not delegate trivial work; stop and ask when spend, public posting, or destructive actions are involved and rules say so.
