#!/usr/bin/env python3
"""Transcribe audio/video with faster-whisper; write .txt .srt .vtt .json.

Usage: transcribe.py INPUT -o OUT_PREFIX [--model small] [--language en]
                     [--prompt "names, jargon"] [--max-chars 42]
Requires: uv pip install faster-whisper (ffmpeg on PATH for non-wav input).
"""
import argparse
import json
import sys
import time
from pathlib import Path


def ts(sec, sep=","):
    ms = int(round(sec * 1000))
    h, ms = divmod(ms, 3_600_000)
    m, ms = divmod(ms, 60_000)
    s, ms = divmod(ms, 1000)
    return f"{h:02}:{m:02}:{s:02}{sep}{ms:03}"


def split_cues(segments, max_chars):
    """Split segments into subtitle-sized cues using word timestamps."""
    cues = []
    for seg in segments:
        words = seg.get("words") or []
        if not words:
            cues.append((seg["start"], seg["end"], seg["text"].strip()))
            continue
        cur, start, prev_end = "", None, seg["start"]
        for w in words:
            token = w["word"]
            if cur and len(cur + token) > max_chars:
                cues.append((start, prev_end, cur.strip()))
                cur, start = "", None
            if start is None:
                start = w["start"]
            cur += token
            prev_end = w["end"]
        if cur.strip():
            cues.append((start, prev_end, cur.strip()))
    return cues


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("input")
    ap.add_argument("-o", "--out", required=True, help="output path prefix, no extension")
    ap.add_argument("--model", default="small")
    ap.add_argument("--language", default=None, help="e.g. en; default auto-detect")
    ap.add_argument("--prompt", default=None, help="initial prompt with names/jargon")
    ap.add_argument("--max-chars", type=int, default=42)
    ap.add_argument("--threads", type=int, default=0, help="CPU threads (0 = auto)")
    a = ap.parse_args()

    try:
        from faster_whisper import WhisperModel
    except ImportError:
        sys.exit("faster-whisper not installed: uv pip install faster-whisper")

    t0 = time.time()
    model = WhisperModel(a.model, device="cpu", compute_type="int8", cpu_threads=a.threads)
    seg_iter, info = model.transcribe(
        a.input, language=a.language, initial_prompt=a.prompt,
        vad_filter=True, word_timestamps=True, beam_size=5,
    )
    print(f"language={info.language} p={info.language_probability:.2f} duration={info.duration:.1f}s", flush=True)

    segments = []
    for s in seg_iter:
        segments.append({
            "start": s.start, "end": s.end, "text": s.text,
            "words": [{"start": w.start, "end": w.end, "word": w.word} for w in (s.words or [])],
        })
        print(f"[{ts(s.start, '.')}] {s.text.strip()}", flush=True)

    out = Path(a.out).expanduser()
    out.parent.mkdir(parents=True, exist_ok=True)
    base = str(out)
    Path(base + ".txt").write_text("\n".join(s["text"].strip() for s in segments) + "\n", encoding="utf-8")
    cues = split_cues(segments, a.max_chars)
    srt = [f"{i}\n{ts(st)} --> {ts(en)}\n{tx}\n" for i, (st, en, tx) in enumerate(cues, 1)]
    Path(base + ".srt").write_text("\n".join(srt), encoding="utf-8")
    vtt = ["WEBVTT\n"] + [f"{ts(st, '.')} --> {ts(en, '.')}\n{tx}\n" for st, en, tx in cues]
    Path(base + ".vtt").write_text("\n".join(vtt), encoding="utf-8")
    Path(base + ".json").write_text(json.dumps({
        "language": info.language, "duration": info.duration, "model": a.model, "segments": segments,
    }, ensure_ascii=False, indent=1), encoding="utf-8")
    print(f"done in {time.time() - t0:.0f}s -> {base}.{{txt,srt,vtt,json}}")


if __name__ == "__main__":
    main()
