---
name: sales-call-summary
description: "Turn a sales call recording or transcript into a structured summary: pains, MEDDIC/BANT notes, objections, next steps, CRM note."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [sales, call-summary, meeting-notes, transcript, meddic, bant, crm, whisper]
    related_skills: [audio-transcription-whisper, crm-data-cleanup-csv, cold-email-sequence, progress-reporting]
---

# Sales call summary

Use when the user gives a discovery, demo or negotiation call (audio/video, a transcript, or rough notes) and wants a usable summary, a CRM note and a follow-up email draft. Facts come only from the call; anything inferred is labeled as such.

## 1. Ask for
- The recording or transcript (`.mp3/.m4a/.wav/.mp4`, `.vtt/.srt/.txt/.docx`), call date, and who was on it (names, company, roles; which speakers are on the user's side).
- Call type (discovery, demo, pricing, renewal) and the deal stage before the call.
- Qualification framework (default MEDDIC-lite; BANT or SPIN on request) and the CRM it goes into.
- Confirmation that participants were told the call was recorded, where required (see Safety).

## 2. Transcribe (if audio/video)
Follow `audio-transcription-whisper`. Short version:
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{raw,work} ~/synus/outputs/<slug>; chmod 700 $P/raw
cd $P && command -v ffmpeg || echo "needs: sudo apt install ffmpeg (ask first)"
python3 -m venv .venv && . .venv/bin/activate && pip install faster-whisper   # PEP 668: no system pip on Ubuntu 24.04
ffmpeg -i raw/call.mp4 -ac 1 -ar 16000 work/call.wav
python3 - <<'PY'
from faster_whisper import WhisperModel
m = WhisperModel("small", device="cpu", compute_type="int8")   # "medium" for accents/noise if the CPU allows
segs, info = m.transcribe("work/call.wav", vad_filter=True,
                          initial_prompt="Product names: <terms the user gave>")
with open("work/transcript.txt", "w", encoding="utf-8") as f:
    for s in segs:
        f.write(f"[{int(s.start // 60):02d}:{int(s.start % 60):02d}] {s.text.strip()}\n")
print("language:", info.language)
PY
```
Run long files in the background with a log (SYNUS.md section 3). Speaker labels: prefer the meeting tool's own transcript if it has them; `pyannote.audio` needs a free Hugging Face token from the vault (ask first); otherwise label speakers from context and mark them "estimated". VTT/SRT: strip cue numbers and timing lines (`pip install webvtt-py` inside the venv, or `grep -vE '^[0-9]+$|-->'`).

## 3. Summarize
Work in chunks: do not load a 2-hour transcript at once. Split by ~15 minutes (`split -l 200 work/transcript.txt work/part-`), summarize each part with timestamps, then merge. Write `~/synus/outputs/<slug>/call-<YYYY-MM-DD>-<company>.md`:
1. **TL;DR** (3 lines): why they took the call, the main pain, the outcome.
2. **Attendees and roles**, with likely decision maker / champion (marked "inferred").
3. **Pains and goals** in the customer's words, each with a short timestamped quote.
4. **Current solution and alternatives** being considered (competitors named).
5. **Qualification**: Metrics, Economic buyer, Decision criteria, Decision process, Identified pain, Champion (or Budget, Authority, Need, Timeline). Each field: what was said + timestamp, or `unknown - ask next call`.
6. **Objections and concerns**, how they were answered, open ones flagged.
7. **Commitments and next steps**: owner, action, due date. Separate what the prospect committed to from what the user committed to.
8. **Risks** to the deal and **questions for the next call**.
9. **CRM note** (under 120 words, plain text) and suggested field updates (stage, close date, amount) as suggestions only.
10. **Follow-up email draft** recapping agreed next steps; draft only.

## Definition of done
- Every claim in sections 3-7 has a timestamp that exists in the transcript (spot-check 5 by `grep`).
- Unknowns shown as unknown, not guessed; inferences labeled.
- Each next step has an owner and a date (or "date not set").
- Files saved under `~/synus/outputs/<slug>/`; transcript kept next to the summary unless the user asks otherwise.

## Pitfalls
- Speech-to-text mishears names, product terms and numbers: check prices, dates and quantities against the audio before reporting them; pass known terms via `initial_prompt`.
- Polite interest ("sounds interesting") is not buying intent; do not inflate stage or probability.
- Mixed-language calls: set `language=` explicitly if detection flips.
- Long calls blow the context budget; chunk and summarize hierarchically.

## Safety
- Recording consent laws differ (US one-party vs all-party states such as California; GDPR in the EU/UK). Do not process a recording the user says was made without required consent. Not legal advice.
- Calls contain personal and confidential business data: files mode 600, out of public repos and URLs. Ask before deleting raw audio or anything you did not create.
- Do not update the CRM, send the follow-up email, or share the summary with third parties without explicit approval. Never print CRM or API credentials from the vault.
- Make no pricing, legal or contract commitments on the user's behalf; flag anything that needs their decision.
