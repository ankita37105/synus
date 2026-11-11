---
name: image-processing-imagemagick
description: "Resize, crop, convert, compress, watermark and batch-process images with ImageMagick. Use for web image optimisation or bulk image edits."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [images, imagemagick, resize, webp, avif, compression, batch, media]
    related_skills: [video-edit-with-ffmpeg, svg-logo-and-icon-creation, on-page-optimization]
---

# Image processing with ImageMagick

Use when the user wants images resized, cropped, converted (WebP/AVIF/PNG/JPEG), compressed for the web, watermarked, given thumbnails, stripped of metadata, or processed in bulk.

## Inputs to ask for
- Source folder or files; output format and max width/height or exact size per use (hero 1920w, card 800w, thumb 300x300).
- Crop rule: fit inside (keep all), fill and center-crop, or pad to canvas with a background color.
- Quality/size budget (e.g. under 200 KB), keep or strip EXIF/GPS, watermark file and position.

## Setup and preflight
```bash
# Ubuntu 24.04 apt ships ImageMagick 6 (`convert`/`mogrify`); IM7 builds use `magick`
command -v magick || command -v convert || sudo -n apt-get install -y imagemagick webp   # ask first if sudo is needed
if command -v magick >/dev/null; then IM=magick; else IM=convert; fi
$IM -version | head -1
$IM -list format | grep -Ei 'webp|avif|heic'   # confirm codecs are available
mkdir -p ~/synus/projects/<slug>/{src,out} ~/synus/outputs/<slug>
```
Below, `$IM` is `magick` on IM7 or `convert` on IM6 (set above). Work on copies: `mogrify` edits in place, so always give it `-path out/`.

## Recipes
```bash
# Fit inside 1600x1600, only shrink, strip metadata, progressive JPEG q82
$IM in.jpg -auto-orient -resize '1600x1600>' -strip -interlace Plane -quality 82 out.jpg

# Square thumbnail, fill and center-crop
$IM in.jpg -auto-orient -resize 300x300^ -gravity center -extent 300x300 -strip thumb.jpg

# Pad to exact canvas (no crop), white background
$IM in.png -resize 1200x630 -background white -gravity center -extent 1200x630 og.png

# Convert to WebP / AVIF
$IM in.jpg -resize '1600x>' -quality 80 -define webp:method=6 out.webp
$IM in.jpg -resize '1600x>' -quality 55 out.avif     # needs AVIF delegate; else use `avifenc` (apt libavif-bin)

# Batch: whole folder to 1200w WebP into out/ (originals untouched)
mogrify -path out -auto-orient -resize '1200x>' -strip -quality 80 -format webp src/*.jpg

# Responsive set for srcset
for w in 480 960 1600; do $IM in.jpg -auto-orient -resize "${w}x>" -strip -quality 80 "out/hero-${w}.webp"; done

# Hit a JPEG size budget
$IM in.jpg -resize '2000x>' -strip -define jpeg:extent=200KB out.jpg

# Watermark bottom-right at 30% opacity, 24px margin
$IM in.jpg \( logo.png -resize 15% -alpha set -channel A -evaluate multiply 0.3 +channel \) \
    -gravity southeast -geometry +24+24 -composite wm.jpg

# Text caption bar
$IM in.jpg -gravity south -background '#0008' -fill white -font DejaVu-Sans -pointsize 36 \
    -splice 0x60 -annotate +0+12 'Caption here' captioned.jpg

# Contact sheet of a folder; GIF from frames
montage src/*.jpg -thumbnail 240x240 -tile 6x -geometry +6+6 -background white sheet.jpg
$IM -delay 10 -loop 0 frames/*.png -layers Optimize anim.gif

# HEIC from phones to JPEG (needs libheif delegate; else `heif-convert` from apt libheif-examples)
$IM IMG_0001.HEIC -auto-orient -quality 90 IMG_0001.jpg

# Extra squeeze after editing (optional; pngquant is lossy, jpegoptim --max is lossy; apt pngquant jpegoptim)
command -v pngquant && pngquant --quality 70-90 --skip-if-larger --output out/x.png src/x.png
command -v jpegoptim && jpegoptim --strip-all --max=85 out/*.jpg
```
For more than a few hundred files run in the background with `nohup ... > ~/synus/logs/<slug>-images.log 2>&1 &` and add `nice -n 10`. For complex Python pipelines, Pillow (`uv pip install pillow pillow-avif-plugin`) is fine too.

## Quality bar / done
- `identify -format '%f %wx%h %b\n' out/*` shows every file at the planned size and within the byte budget; file count matches input count.
- Open 2-3 outputs (or a `montage` sheet) and look: no squashed aspect ratios, wrong rotation, banding or ugly crops cutting off faces/text.
- Metadata stripped when asked (`identify -verbose out/x.jpg | grep -i gps` returns nothing).
- Summary table in `~/synus/outputs/<slug>/README.md`: before/after total size and the exact command.

## Pitfalls
- Phone photos look rotated: always `-auto-orient` before resizing.
- `-resize 800x600` keeps aspect (fits inside); `800x600!` distorts; `800x600^` fills; `>` only shrinks.
- `mogrify` without `-path` overwrites originals.
- IM6 security policy (`/etc/ImageMagick-6/policy.xml`) blocks PDF/large images; render PDFs with `pdftoppm` (poppler-utils) instead of editing the system policy.
- Huge images exhaust memory: add `-limit memory 512MiB -limit map 1GiB`.
- PNG with transparency converted to JPEG turns black: add `-background white -flatten`.

## Safety
- Never process untrusted image files with permissive policies; ImageMagick has had file-read exploits via crafted inputs. Keep the default policy and handle SVG/MVG/PS from unknown sources with care.
- Respect copyright and licenses: do not remove other people's watermarks or credits, and do not use images scraped from sites whose terms forbid it.
- Ask before deleting or overwriting originals and before publishing or uploading images anywhere.
- Strip GPS/EXIF before publishing personal photos and tell the user you did.
