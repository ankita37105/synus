---
name: meeting-notes-to-actions
description: "Turn meeting notes, transcripts or recordings into a clean summary, decisions and an owner/due-date action list."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [productivity, meetings, meeting-notes, meeting-minutes, meeting-summary, minutes, action-items, decisions, transcripts, notes, tasks, follow-up]
    related_skills: [audio-transcription-whisper, sales-call-summary, email-draft-assistant, weekly-planning-and-review, docx-pdf-xlsx-generation]
---

# Meeting notes to actions

Use when the user gives raw meeting notes, a chat log, a transcript (txt/vtt/srt/docx) or a recording and wants minutes, decisions and a follow-up list they can paste into a tracker or email. For sales calls specifically, prefer `sales-call-summary`.

## 1. Ask for (once, then proceed with defaults)
- The source files and the meeting name/date (default: file date). Attendee names and roles if not in the notes.
- Output wanted: markdown minutes (default), docx/PDF, CSV for a tracker, `.ics` reminders for due dates.
- Where actions go: just files (default), or a tracker/board the user already uses. Pushing to any external system is `ask_first`.
- Confidentiality: who will read the minutes. Off-the-record parts must be dropped, not paraphrased.

## 2. Setup
```bash
S=<slug>; P=~/synus/projects/$S; mkdir -p $P/{raw,work} ~/synus/outputs/$S
cp <uploads> $P/raw/ && chmod 600 $P/raw/*
command -v ffmpeg pandoc python3                        # pandoc: docx in/out (sudo apt install pandoc, ask first)
```
- Recording: follow `audio-transcription-whisper` (faster-whisper, free, CPU ok). Keep timestamps.
- `.docx` input: `pandoc raw/notes.docx -t plain -o work/notes.txt`. PDF: `pdftotext -layout` (poppler-utils).
- `.vtt`/`.srt`: strip cue numbers and timings but keep speaker labels:
  `grep -vE '^[0-9]+$|-->|^WEBVTT|^$' raw/call.vtt > work/notes.txt`

## 3. Procedure
1. Read the whole text first (`wc -w`; chunk by ~3000 words or by agenda item if long). Note agenda items and speakers.
2. Get a first-pass candidate list with the bundled script (heuristic, stdlib only):
   ```bash
   python3 <skill_dir>/scripts/extract_actions.py work/notes.txt --meeting "Weekly sync" --date 2026-11-11 --out work/
   ```
   It finds checkboxes, `TODO/Action/AI:` lines, `@name` mentions, "X will ..." and "by <date>" phrases, writes `work/actions.csv` + `work/actions.md`, and with `--ics` a `work/actions.ics` of due items. Treat it as a recall aid, never as the final list.
3. Read the notes yourself and build the real list. Each action: **verb-first task, one owner (a person, not "team"), due date (ISO), source quote/timestamp, status**. Split compound actions. Mark anything unclear as `owner: ?` / `due: ?` instead of inventing.
4. Decisions: separate list, each with who decided and any condition. Open questions / parking lot: separate list.
5. Minutes structure (`~/synus/outputs/<slug>/minutes-<YYYY-MM-DD>.md`):
   - Title, date, attendees, absent
   - TL;DR (3 bullets max)
   - Decisions
   - Action items table: `# | Action | Owner | Due | Source`
   - Discussion by agenda item (short, neutral, no blame)
   - Open questions, next meeting
6. Optional exports: `pandoc minutes.md -o minutes.docx` (or PDF via `docx-pdf-xlsx-generation`); `actions.csv` with columns `title,owner,due,status,notes` for import into Trello/Jira/Notion/Sheets; `.ics` for personal reminders.
7. Optional follow-up email: draft it with `email-draft-assistant`. Draft only; sending is always ask-first.
8. Recurring meetings: keep `~/synus/projects/<slug>/actions-log.csv` and, at the next meeting, list carried-over open items first.

## In Synus cloud (no shell)
No shell, ffmpeg, pandoc, pdftotext, whisper or `extract_actions.py`: skip the Setup block and the script in step 2 (do the candidate scan yourself: checkboxes, TODO/Action lines, @mentions, "X will...", "by <date>").
- Inputs: `read_file` for txt/vtt/srt/docx/pdf uploads (ignore cue numbers and timings, keep speaker labels). Recordings are transcribed by the platform's `transcribe_audio` tool; use that transcript (with timestamps if given) as the source. Do not send audio anywhere else.
- Deliver with `create_file`:
  - `kind=md` minutes in the step 5 structure (default), or `kind=docx`/`kind=pdf` with the same Markdown.
  - `kind=csv` (or `xlsx`) actions with header `title,owner,due,status,notes`, ISO dates, `?` for unknowns.
  - Reminders: `kind=txt` named `actions.ics` with a complete iCalendar (`BEGIN:VCALENDAR`, `VERSION:2.0`, `PRODID:-//Synus//Actions//EN`, one all-day `VEVENT` per dated action with `UID`, `DTSTAMP`, `DTSTART;VALUE=DATE:YYYYMMDD`, `SUMMARY:<owner>: <action>`, `END:VCALENDAR`); tell the user to rename to `.ics` if needed.
- Follow-up email: draft in chat only; never send.

## Definition of done
- Every action has a verb, a named owner (or explicit `?`), and a due date (or explicit `?`); no duplicates.
- Each action and decision traces to a line or timestamp in the source (spot-check 3).
- Summary fits on one screen; attendee names spelled as in the source.
- Files are in `~/synus/outputs/<slug>/` and the final message lists them plus the count of actions and unresolved `?` fields.

## Pitfalls
- "We should..." is often a suggestion, not a commitment. Only list it as an action if someone accepted it; otherwise put it in open questions.
- Relative dates ("next Friday", "EOW") must be resolved against the meeting date, not today. State the assumption.
- Transcripts mis-hear names and numbers; flag low-confidence ones instead of guessing.
- Decisions reversed later in the same meeting: keep only the final one.
- Do not attribute opinions to people when the transcript has no speaker labels.

## Safety
- Meeting content is confidential: files mode 600, never in public repos or URLs, no uploading to third-party transcription/summarization services without the user's OK.
- Only process recordings the user has the right to use; recording laws differ by country (some require all-party consent). If consent is unclear, say so.
- Do not create tickets, send emails or post to chat tools without approval (`ask_first`). Tracker logins come from vault labels (SYNUS.md section 5); never print them.
- Do not add HR, legal or performance judgments about people to minutes. Legal/HR topics in minutes are a record, not advice.
