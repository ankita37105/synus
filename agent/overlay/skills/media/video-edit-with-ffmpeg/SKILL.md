---
name: video-edit-with-ffmpeg
description: "Cut, join, transcode, resize, caption and compress video with ffmpeg on the VPS. Use for any video editing or conversion task."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [video, ffmpeg, transcode, subtitles, compression, media]
    related_skills: [audio-transcription-whisper, image-processing-imagemagick, podcast-show-notes]
---

# Video editing with ffmpeg

Use when the user wants a video trimmed, joined, converted, resized for a platform, captioned, compressed, watermarked, or turned into a GIF/thumbnails/audio.

## Inputs to ask for (only what you cannot infer)
- Source files (path on the VPS, or a URL the user has rights to).
- Target: platform/aspect (16:9, 9:16 vertical, 1:1), max size or bitrate, length, format (mp4/H.264+AAC is the safe default).
- Cuts as timestamps (`HH:MM:SS.mmm`), captions wanted (burned-in or soft), logo/watermark file.

## Setup and preflight
```bash
command -v ffmpeg ffprobe || sudo -n apt-get install -y ffmpeg   # ask first if sudo is needed
mkdir -p ~/synus/projects/<slug>/{src,work} ~/synus/outputs/<slug>
ffprobe -v error -show_entries format=duration,size:stream=codec_name,width,height,r_frame_rate -of compact src/in.mp4
df -h ~ | tail -1                                               # video eats disk; check before starting
```
Never overwrite originals: write to `work/` and `~/synus/outputs/<slug>/`. Do not pass `-y` onto a path that holds the user's source.

## Recipes
```bash
# Trim, frame-accurate (re-encode). Fast but keyframe-aligned: add -c copy instead.
ffmpeg -ss 00:01:05 -to 00:02:30 -i in.mp4 -c:v libx264 -crf 20 -preset medium -c:a aac -b:a 160k cut.mp4

# Join clips with same codecs (list.txt lines: file 'a.mp4')
ffmpeg -f concat -safe 0 -i list.txt -c copy joined.mp4
# Join mixed clips: normalise each first (same size/fps/codec), then concat.
ffmpeg -i a.mov -vf "scale=1920:1080:force_original_aspect_ratio=decrease,pad=1920:1080:(ow-iw)/2:(oh-ih)/2,fps=30" -c:v libx264 -crf 20 -c:a aac -ar 48000 a.mp4

# Web-friendly transcode / compress (lower CRF = better; 18-28 range)
ffmpeg -i in.mov -c:v libx264 -crf 23 -preset slow -pix_fmt yuv420p -c:a aac -b:a 128k -movflags +faststart out.mp4

# Fit a size budget: bitrate_kbps = target_MB*8192/seconds - audio_kbps ; two-pass
ffmpeg -y -i in.mp4 -c:v libx264 -b:v 2500k -pass 1 -an -f null /dev/null && \
ffmpeg -i in.mp4 -c:v libx264 -b:v 2500k -pass 2 -c:a aac -b:a 128k out.mp4

# Vertical 9:16 for Shorts/Reels/TikTok (center crop)
ffmpeg -i in.mp4 -vf "crop=ih*9/16:ih,scale=1080:1920" -c:v libx264 -crf 21 -c:a copy vertical.mp4

# Burn in subtitles (from audio-transcription-whisper .srt); soft subs: -i subs.srt -c copy -c:s mov_text
ffmpeg -i in.mp4 -vf "subtitles=subs.srt:force_style='FontSize=22,Outline=2'" -c:a copy captioned.mp4

# Watermark bottom-right, 24px margin
ffmpeg -i in.mp4 -i logo.png -filter_complex "[1]scale=180:-1[l];[0][l]overlay=W-w-24:H-h-24" -c:a copy wm.mp4

# Audio: extract, replace, normalise loudness (-16 LUFS web/podcast)
ffmpeg -i in.mp4 -vn -ac 1 -ar 16000 audio16k.wav                 # for transcription
ffmpeg -i in.mp4 -i music.mp3 -map 0:v -map 1:a -c:v copy -shortest newaudio.mp4
ffmpeg -i in.mp4 -af loudnorm=I=-16:TP=-1.5:LRA=11 -c:v copy loud.mp4

# Thumbnails, contact sheet, GIF
ffmpeg -ss 00:00:10 -i in.mp4 -frames:v 1 -q:v 2 thumb.jpg
ffmpeg -i in.mp4 -vf "fps=1/30,scale=320:-1,tile=4x4" -frames:v 1 sheet.jpg
ffmpeg -ss 5 -t 4 -i in.mp4 -vf "fps=12,scale=480:-1:flags=lanczos,split[a][b];[a]palettegen[p];[b][p]paletteuse" clip.gif

# Speed up 2x (video + audio)
ffmpeg -i in.mp4 -filter_complex "[0:v]setpts=0.5*PTS[v];[0:a]atempo=2.0[a]" -map "[v]" -map "[a]" fast.mp4
```

## Long jobs
Encodes over a couple of minutes go to the background with a log (see SYNUS.md section 3):
```bash
nohup ffmpeg -nostdin -hide_banner -i in.mov ... out.mp4 > ~/synus/logs/<slug>-encode.log 2>&1 &
echo $! > ~/synus/logs/<slug>-encode.pid
```
Use `nice -n 10` so other services on the VPS stay responsive. Check back with `tail -3` on the log; report completion.

## Quality bar / done
- `ffprobe` on the output shows expected duration (within 0.1 s of plan), resolution, codecs, and file size within budget.
- Spot-check: extract 3 frames (start/middle/end) and look at them; audio present and in sync (`ffmpeg -i out.mp4 -af volumedetect -f null - 2>&1 | grep mean_volume`).
- Plays in browsers: H.264 `yuv420p` + AAC + `+faststart` for mp4.
- Deliverable in `~/synus/outputs/<slug>/` with a one-line note of the exact command used.

## Pitfalls
- `-ss` before `-i` with `-c copy` cuts on keyframes: off by seconds. Re-encode for exact cuts.
- Concat demuxer silently breaks with mismatched codecs/fps/sample rates: normalise first.
- Odd dimensions fail with libx264: use `scale=-2:720`.
- Variable frame rate phone footage drifts out of sync: add `-fps_mode cfr -r 30`.
- No GPU on most VPSes: `-preset slow` on a 1-hour 1080p file can take hours. Estimate first on a 30 s sample.

## Safety
- Only edit footage the user owns or has rights to; do not strip watermarks or DRM, or rip from streaming sites against their terms.
- Ask before deleting source/intermediate files, before uploading or publishing anywhere, and before jobs likely to run for hours or fill the disk.
- If an upload needs a login, use the vault label only (never print the secret); see `website-login-with-vault-credentials`.
