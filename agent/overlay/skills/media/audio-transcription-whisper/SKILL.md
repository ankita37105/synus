---
name: audio-transcription-whisper
description: "Transcribe audio/video to text, SRT and VTT locally with faster-whisper or whisper.cpp. Use for transcripts, captions or meeting notes."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [transcription, whisper, faster-whisper, whisper-cpp, subtitles, speech-to-text, audio]
    related_skills: [video-edit-with-ffmpeg, podcast-show-notes]
---

# Local audio transcription with Whisper

Use when the user wants a transcript, subtitles, or searchable text from audio or video. Runs on the VPS CPU: free, private, no audio leaves the server.

## Inputs to ask for
- File path(s) or a URL the user has rights to; language (or auto-detect); output formats (txt, srt, vtt, json).
- Accuracy vs speed: model `small` is the default; `medium`/`large-v3` for hard audio if RAM and time allow.
- Speaker labels needed? (Not built in; see pitfalls.)

## Setup
```bash
command -v ffmpeg || echo "need ffmpeg (sudo apt-get install -y ffmpeg; ask first)"
free -g | awk '/Mem/{print $2" GB RAM"}'; nproc
mkdir -p ~/synus/projects/<slug> && cd ~/synus/projects/<slug>
uv venv && uv pip install faster-whisper          # CPU, int8; downloads the model on first run (~0.5-3 GB)
cp <this-skill-dir>/scripts/transcribe.py .
```
Model sizing on CPU (int8): `base` ~1 GB RAM, `small` ~2 GB, `medium` ~5 GB, `large-v3` ~10 GB. Rough speed with 4 cores: `small` about 1x-3x real time. Check RAM first; do not OOM the user's VPS.

Alternative, lowest memory, no Python: whisper.cpp
```bash
sudo -n apt-get install -y git cmake build-essential   # ask first if sudo is needed
git clone --depth 1 https://github.com/ggml-org/whisper.cpp ~/synus/tools/whisper.cpp
cd ~/synus/tools/whisper.cpp && cmake -B build && cmake --build build -j --config Release
sh ./models/download-ggml-model.sh small
ffmpeg -i in.mp3 -ar 16000 -ac 1 -c:a pcm_s16le in16k.wav
./build/bin/whisper-cli -m models/ggml-small.bin -f in16k.wav -l auto -osrt -ovtt -otxt -of out
```

## Procedure (faster-whisper)
1. Normalise input (avoids codec surprises): `ffmpeg -i in.m4a -ac 1 -ar 16000 in16k.wav`.
2. Test on a 60 s sample to measure speed and quality: `ffmpeg -t 60 -i in16k.wav sample.wav`, run step 3 on it, time it.
3. Run the helper (writes `.txt .srt .vtt .json` at the `-o` prefix):
   ```bash
   .venv/bin/python transcribe.py in16k.wav -o ~/synus/outputs/<slug>/episode1 --model small --language en
   ```
   Long files go to the background: `nohup .venv/bin/python transcribe.py ... > ~/synus/logs/<slug>-transcribe.log 2>&1 &` and record the PID.
4. Clean up names and jargon with `--prompt "Synus, Caddy, Kubernetes"` (biases spelling) or a find/replace pass. Never change what speakers actually said.
5. Deliver files in `~/synus/outputs/<slug>/`; report duration, model, language and runtime.

## Quality bar / done
- Every output exists and the last SRT cue ends within a few seconds of the media duration (`ffprobe`).
- Read 3 random passages against the audio; errors are rare and names are right.
- No hallucinated loops (same sentence repeated) in silent stretches; the helper keeps the VAD filter on.
- Subtitles: lines under ~42 chars (the helper splits long segments by word timestamps).

## Pitfalls
- Wrong language detection on short or music-heavy intros: pass `--language`.
- Whisper invents text on silence/music: keep VAD on, trim long silences.
- `large-v3` on a small VPS can take many hours and swap; estimate from the sample first.
- Speaker diarization needs pyannote (gated Hugging Face model, token from the vault by label) and lots of RAM; offer it, do not assume it.
- First run downloads models from Hugging Face: needs disk and outbound network.

## Safety
- Transcribe only recordings the user has the right to process; for calls and meetings, note that recording-consent laws vary and all parties may need to agree.
- Transcripts can contain personal data: keep them in the project/outputs dirs; do not publish or send them without asking.
- Medical or legal recordings: the transcript is a machine draft, not a certified record or professional advice.
