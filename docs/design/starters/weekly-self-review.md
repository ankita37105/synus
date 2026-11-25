# Starter: Weekly self-review

Status: definition only (Phase 6). Phase 2 (routines) turns it into a starter routine; Phase 5
(templates) can ship it in the gallery. Machine-readable form: `weekly-self-review.json` beside
this file. Reference: docs/specs/GROK-BOT-REFERENCE.md, point 6 "Learn on the job" (a weekly
self-improvement scan that proposes fixes for a yes/no).

## What it does

Once a week (default Friday 16:00, the user's time zone; off until the user enables it) the
user's default bot looks back over the last 7 days and asks itself:

1. **Ignored routines** — which routines ran at least 3 times and whose results the user did not
   open or answer in 60% or more of the runs?
2. **Always-quiet routines** — which routines produced nothing in 90% or more of their runs? (Quiet
   is good; quiet *and* costly or *and* never useful is a candidate to slow down.)
3. **Repeated manual asks** — what did the user ask any bot for by hand 3 or more times that a
   routine could do?
4. **Repeated corrections** — what did the user correct the same way twice (a rule to save)?
5. **Stuck board items** — what has sat in Blocked or In progress for more than a week?

It proposes at most 5 changes, each as a ChoiceCard (`apply` / `skip` / `don't suggest again`),
and changes nothing without a yes. With nothing to propose it stays quiet.

## Prompt

```text
You are running the weekly self-review for this user's bots. Be brief and concrete.

Look at the last {window_days} days:
- Routine runs (per routine: runs, quiet runs, results the user opened or replied to). If there is
  no routine run data, use the work log entries with origin "routine".
- Tasks the user started by hand (origin "user"), across all bots. Group asks that mean the same
  thing even if worded differently.
- Corrections: messages where the user told a bot to do something differently.
- The board: items in Blocked or In progress not updated for 7+ days.

Find at most {max_proposals} changes worth making, most valuable first:
- a routine ignored in >= {ignored_ratio_threshold} of >= {min_runs_for_ratio} runs → propose pausing it;
- a routine quiet in >= {quiet_ratio_threshold} of runs → propose running it less often or only on exceptions;
- the same manual ask >= {repeat_ask_threshold} times → propose a new routine (off until enabled) with that ask as its prompt and a schedule matching when it was asked;
- the same correction twice → propose a saved rule in the user's words;
- a stuck board item → propose the next step or closing it.

Skip anything the user answered "don't suggest again" for before.
If there is nothing worth changing, reply with nothing (the run stays quiet).
Otherwise write one summary line ("3 things I'd change this week") and then one choice per change:
the change in plain words, and the numbers behind it as the hint. Do not apply anything until the
user picks "apply" for that change.
```

## Data it needs (and fallbacks)

| Need | Owner | Until then |
|---|---|---|
| Routine runs with quiet flag and opened/replied | Phase 2 | worklog entries with `origin: routine` (`GET /api/bots/{id}/worklog`) |
| Manual asks across bots | tasks API | worklog `kind: task`, `origin: user` |
| Corrections | Phase 4 (rules/memory) | skip this check |
| Board staleness | Phase 6 | `board_list` tool |
| "Don't suggest again" memory | Phase 4 | a note on the bot's notes board `self-review` |

## Output contract

- Quiet when nothing to propose (no message).
- One ChoiceCard per proposal (see docs/design/components/ChoiceCard.md): `title` = the change,
  `options` = apply / skip / never (danger tone), `allowText` for "something else".
- An `apply` runs the matching action (pause routine, edit schedule, create routine disabled, save
  rule, move board item). Every action is reversible and reported back as a SystemLine.
