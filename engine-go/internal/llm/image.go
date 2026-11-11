package llm

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"sync"

	_ "image/gif" // registers the gif decoder (first frame)

	_ "golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// Image limits.
const (
	MaxImageSide   = 1568       // long side after downscaling, in pixels
	MaxImagePixels = 40_000_000 // decoded size above which an image is refused
	MaxImages      = 4          // images per turn
	MaxImageBytes  = 5 << 20    // total encoded bytes per turn
	jpegQuality    = 85
)

// Part is one piece of a multi-part message. Type is "text" or "image"; an
// image carries MIME (image/jpeg or image/png once prepared) and raw Data.
type Part struct {
	Type string
	Text string
	MIME string
	Data []byte
}

// TextPart builds a text part.
func TextPart(s string) Part { return Part{Type: "text", Text: s} }

// ImagePart wraps already-prepared image bytes (see PrepareImage).
func ImagePart(mime string, data []byte) Part { return Part{Type: "image", MIME: mime, Data: data} }

// HasImages reports whether any message carries an image part.
func HasImages(msgs []Message) bool {
	for _, m := range msgs {
		for _, p := range m.Parts {
			if p.Type == "image" {
				return true
			}
		}
	}
	return false
}

// decodeGate bounds how many large decodes run at once (memory).
var decodeGate = make(chan struct{}, 2)

// ErrImageTooLarge is returned for images over MaxImagePixels.
var ErrImageTooLarge = errors.New("the image is too large (over 40 megapixels)")

// ImageBudget enforces the per-turn image count and byte caps.
type ImageBudget struct {
	mu    sync.Mutex
	count int
	bytes int
}

// Add prepares data and charges it to the budget.
func (b *ImageBudget) Add(data []byte) (Part, error) {
	b.mu.Lock()
	count, left := b.count, MaxImageBytes-b.bytes
	b.mu.Unlock()
	if count >= MaxImages {
		return Part{}, fmt.Errorf("at most %d images can be viewed per message", MaxImages)
	}
	if left < 8<<10 {
		return Part{}, errors.New("the images in this message are already too large in total (5 MB)")
	}
	p, err := prepareImage(data, left)
	if err != nil {
		return Part{}, err
	}
	b.mu.Lock()
	b.count++
	b.bytes += len(p.Data)
	b.mu.Unlock()
	return p, nil
}

// PrepareImage validates, downscales (long side <= 1568 px) and re-encodes an
// image as JPEG (opaque) or PNG (transparent), dropping all metadata. It
// accepts png, jpeg, gif (first frame), webp, bmp and tiff.
func PrepareImage(data []byte) (Part, error) { return prepareImage(data, MaxImageBytes) }

func prepareImage(data []byte, limit int) (Part, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Part{}, errors.New("not a supported image (png, jpeg, gif, webp, bmp, tiff)")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return Part{}, errors.New("the image is empty")
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return Part{}, ErrImageTooLarge
	}
	decodeGate <- struct{}{}
	defer func() { <-decodeGate }()
	img, _, err := image.Decode(bytes.NewReader(data)) // gif: first frame
	if err != nil {
		return Part{}, errors.New("the image is corrupt or unsupported")
	}
	side := MaxImageSide
	for attempt := 0; attempt < 4; attempt++ {
		scaled := downscale(img, side)
		for _, q := range []int{jpegQuality, 70, 55} {
			out, mime, err := encodeImage(scaled, q, limit)
			if err != nil {
				return Part{}, err
			}
			if len(out) <= limit {
				return Part{Type: "image", MIME: mime, Data: out}, nil
			}
		}
		side = side * 2 / 3
	}
	return Part{}, errors.New("the image is too large to send even after shrinking it")
}

func downscale(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	long := w
	if h > long {
		long = h
	}
	if long <= maxSide {
		return src
	}
	nw, nh := w*maxSide/long, h*maxSide/long
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	if w*h > 12_000_000 {
		xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	}
	return dst
}

func isOpaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

// encodeImage writes JPEG when the image is opaque (or PNG would be too big,
// in which case it is flattened onto white), PNG otherwise.
func encodeImage(img image.Image, q, limit int) ([]byte, string, error) {
	if !isOpaque(img) {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", errors.New("could not re-encode the image")
		}
		if buf.Len() <= limit && buf.Len() <= 3<<20 {
			return buf.Bytes(), "image/png", nil
		}
		img = flatten(img)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
		return nil, "", errors.New("could not re-encode the image")
	}
	return buf.Bytes(), "image/jpeg", nil
}

func flatten(img image.Image) image.Image {
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Over)
	return dst
}
