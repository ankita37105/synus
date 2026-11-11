---
name: podcast-show-notes
description: "Turn a podcast episode or transcript into show notes: summary, chapters with timestamps, key quotes, links and social posts. Use after recording."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [podcast, show-notes, chapters, transcript, summary, content, media]
    related_skills: [audio-transcription-whisper, video-edit-with-ffmpeg, social-content-calendar, content-brief]
---

# Podcast show notes

Use when the user has an episode (audio, video or transcript) and wants publish-ready notes: title options, summary, timestamped chapters, key takeaways, quotes, mentioned links, guest bio and optional social posts.

## Inputs to ask for
- The episode file or transcript; show name, episode number, host and guest names (spelled right) and the guest's preferred links.
- Target platform(s): Spotify/Apple description (plain text, ~4000 char limit), YouTube (chapters need `00:00` first), website post (Markdown/HTML).
- Tone and a past episode's notes as a style sample, if they have one. Sponsor reads or CTA text to include verbatim.

## Procedure
1. Project dir: `~/synus/projects/<show-slug>/ep<NN>/`. Copy the episode into `src/`.
2. Transcript: if none, run `audio-transcription-whisper` with `--prompt "<host>, <guest>, <brand names>"` to get `episode.json` + `.srt`.
3. Chunk for reading: `python3 <this-skill-dir>/scripts/transcript_chunks.py episode.json --minutes 5 > chunks.md` (this skill's helper; works on the helper's JSON, `.srt` or `.vtt`). Read chunk by chunk instead of loading a huge transcript at once.
4. Chapters: 5-12 for a 30-60 min episode, each at a real topic change, first at `00:00`, titles 3-7 words, at least 1-2 min apart. Take timestamps from the chunk headers / cue times, never invent them.
5. Write `show-notes.md` with this structure:
   ```
   # <Title>                      (offer 3 title options at the top for the user to pick)
   <2-3 sentence hook: who, what, why listen>
   ## In this episode             (3-6 bullet takeaways, concrete)
   ## Chapters                    00:00 Intro / 03:12 ... 
   ## Quotes                      (2-4 verbatim quotes with timestamp, checked against audio)
   ## Links and resources         (only links actually mentioned or supplied by the user)
   ## About the guest             (from the user or guest's own bio; no guessing)
   ## Credits / CTA / sponsor     (verbatim from the user)
   ```
6. Variants on request: `description-spotify.txt` (plain text, no Markdown, under 4000 chars), `youtube-description.txt` (chapters block), 3 social posts (X under 280 chars, LinkedIn, Instagram caption) linking to the episode.
7. Put deliverables in `~/synus/outputs/<show-slug>/ep<NN>/` and report the file list with the chosen chapter count.

## Quality bar / done
- Every timestamp maps to the right moment (spot-check 3 against the audio or SRT); YouTube chapters start at `00:00` and are ascending.
- Names, titles, companies and numbers match the transcript; quotes are verbatim, not paraphrased.
- Every link resolves (`curl -sI -o /dev/null -w '%{http_code}' <url>` gives 2xx/3xx) and was actually mentioned or supplied.
- Character limits respected per platform (`wc -m`). No filler like "In this fascinating episode".
- Summary makes no claim that is not in the episode.

## Pitfalls
- Whisper misspells names and brands: fix from the user's spelling list, not by guessing.
- Timestamps shift if the published audio has a different intro/ad insert than the file you transcribed: ask which cut is final and offset if needed.
- Long transcripts blow up context: summarise per chunk, then summarise the summaries.
- Do not drop sponsor disclosures; they are often legally required.

## Safety
- Never publish or post notes, descriptions or social posts yourself unless the user explicitly asks; if they do and it needs a login, use the vault label only and never print the secret.
- Medical, legal or financial claims made on the show: summarise as what the speaker said, and add "informational, not professional advice" where the episode gives advice.
- Do not fabricate guest bios, credentials, quotes or links. Respect guests' requests to cut material.
