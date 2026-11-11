---
name: weekly-planning-and-review
description: "Run a weekly review and plan: gather last week's work, pick 3-5 priorities, time-block the week, and schedule a recurring check-in."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [productivity, planning, weekly-review, goals, okr, time-blocking, tasks]
    related_skills: [meeting-notes-to-actions, progress-reporting, plan-and-execute, scheduled-job-design, knowledge-base-organizer]
---

# Weekly planning and review

Use when the user wants help deciding what to work on this week, a Friday/Sunday review of what got done, or a standing weekly ritual that runs on schedule and leaves a plan file waiting for them.

## 1. Ask for (first run only; save answers to `profile.md`)
- Goals for the quarter (3 max) and what "a good week" means to them.
- Where tasks live: a `TASKS.md`/todo.txt file, CSV export from a tracker, calendar `.ics` export, git repos to scan, meeting action lists from `meeting-notes-to-actions`.
- Working hours, timezone, fixed commitments, preferred deep-work blocks.
- Review day/time and how they want the result: file only (default), or a notification via the Synus app.
Do not ask for calendar or email passwords. If a source needs a login, use a vault label (SYNUS.md section 5) and ask first.

## 2. Setup
```bash
S=weekly-planning; P=~/synus/projects/$S; mkdir -p $P/{inbox,weeks} ~/synus/outputs/$S
cd $P; [ -f profile.md ] || printf '# Planning profile\n\n## Quarter goals\n\n## Hours / timezone\n\n## Fixed commitments\n' > profile.md
uv venv -q .venv && uv pip install -q --python .venv/bin/python icalendar python-dateutil   # only if reading .ics exports; run parsers with .venv/bin/python
date +%G-W%V                                              # ISO week id, e.g. 2026-W46
```
Week files: `weeks/<YYYY>-W<NN>.md`. Keep everything plain markdown so the user can edit it anywhere.

## 3. Review (last week)
1. Collect evidence, newest first; keep each source to a short list (`head`, `wc -l`):
   - Last plan: `weeks/<last-week>.md` - which priorities were hit, partly, missed.
   - Tasks: `grep -nE '^\s*- \[x\]' TASKS.md` (done) vs `- \[ \]` (open); todo.txt: `grep '^x ' todo.txt`.
   - Code work: `for d in ~/synus/projects/*/; do git -C "$d" log --since='7 days ago' --oneline 2>/dev/null | sed "s|^|$(basename $d): |"; done`
   - Calendar export: parse `.ics` with `icalendar` + `dateutil.rrule` for recurring events; sum meeting hours.
   - Open meeting actions: `~/synus/projects/*/actions-log.csv` rows with `status=open`.
2. Write the review section: **Done** (outcomes, not activity), **Slipped** (with one-line reason), **Learned**, **Hours in meetings vs focus** (if calendar data), **Carry-over** list.
3. Ask at most 3 reflection questions if the user is present; if running unattended, leave them as prompts at the bottom.

## 4. Plan (this week)
1. Candidate list = carry-over + open tasks + new asks + quarter-goal next steps. Deduplicate.
2. Pick **3-5 priorities**, each tied to a quarter goal, with a concrete finish line ("draft sent to Ana", not "work on draft"). Everything else is "if time" or explicitly deferred.
3. Estimate each priority in hours; compare to available focus time (working hours minus fixed commitments minus ~20% buffer). If over capacity, cut or defer and say which.
4. Time-block: assign priorities to deep-work slots, batch small tasks, keep a buffer block daily. Optional: write `weeks/<week>.ics` the user can import (VEVENTs with `TZID`), never write into their calendar directly without approval.
5. Week file template:
   ```markdown
   # Week 2026-W46 (Nov 9 - Nov 15)
   ## Review of last week
   ## Priorities (3-5)
   1. [ ] <outcome> - goal: <Q goal> - est 4h - block: Tue 09-11
   ## If time
   ## Deferred (and why)
   ## Calendar load: 9h meetings / 22h focus available
   ## Questions for you
   ```
6. Copy to `~/synus/outputs/weekly-planning/<week>.md` and give the user the 3-5 priorities in the final message.

## 5. Make it recurring (if asked)
Create a scheduled job with the built-in scheduler (`cronjob_manage`) per `scheduled-job-design`, e.g. Fridays 16:00 user time. The job prompt must be self-contained: "Load skill weekly-planning-and-review. Project ~/synus/projects/weekly-planning. Read profile.md and the last week file, run Review and Plan, write weeks/<ISO week>.md and copy to outputs, report the priorities in 5 lines. Do not send email or edit any calendar." Confirm the timezone; schedulers often run in UTC.

## Definition of done
- Week file exists with review, 3-5 outcome-based priorities, capacity check and deferred list.
- Every "Done" item traces to evidence (task, commit, file, note); nothing invented.
- Planned hours do not exceed available focus hours, or the overage is stated.
- If scheduled: job listed, next run time stated in the user's timezone.

## Pitfalls
- More than 5 priorities is a wish list. Push back.
- Activity is not outcome: "12 commits" says less than "login shipped".
- Recurring calendar events and all-day events skew hour totals; expand RRULEs and skip all-day items when summing.
- ISO week numbers differ from US week numbering around New Year; always show the date range too.
- Unattended runs cannot ask questions: write them into the file instead of blocking.

## Safety
- Plans and reviews can contain personal and work-confidential details: keep files mode 600 inside `~/synus/`, never in public repos.
- Never accept invites, move meetings, email people or update shared trackers without approval (`ask_first`).
- Coaching tone, not judgment. If the user mentions burnout or health issues, be supportive and suggest professional help where appropriate; this is not medical or psychological advice.
