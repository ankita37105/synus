package cloudagent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
)

// noVisionNote is shown to the user when the model rejected images.
const noVisionNote = "Note: this model can't see images, so I answered without them. Pick a vision model (e.g. claude-opus-5-5, gpt-*o, gemini) to have images read.\n\n"

// attachedRe matches the lines the web app appends for uploaded files.
var attachedRe = regexp.MustCompile(`\[Attached file: (.*?) \(file_id: ([A-Za-z0-9_-]{1,64})\)\]`)

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true, ".tif": true, ".tiff": true}

// isImageFile guesses from metadata whether a stored file is a raster image.
func isImageFile(f files.File) bool {
	m := strings.ToLower(f.Mime)
	if strings.HasPrefix(m, "image/") {
		return !strings.Contains(m, "svg")
	}
	return imageExts[strings.ToLower(filepath.Ext(f.Name))]
}

// attachImages turns the image files referenced by text into message parts.
// The text part comes first, followed by one note per image it could not use.
func (a *Agent) attachImages(ctx context.Context, r *run, text string) []llm.Part {
	if a.cfg.Files == nil || r.noVision {
		return nil
	}
	seen := map[string]bool{}
	var imgs []llm.Part
	var notes []string
	for _, m := range attachedRe.FindAllStringSubmatch(text, -1) {
		id := m[2]
		if seen[id] {
			continue
		}
		seen[id] = true
		f, data, err := a.cfg.Files.Get(ctx, r.in.Task.UserID, id)
		if err != nil || !isImageFile(f) {
			continue
		}
		p, err := r.images.Add(data)
		if err != nil {
			notes = append(notes, fmt.Sprintf("[Image %s could not be shown to you: %s]", f.Name, err))
			continue
		}
		imgs = append(imgs, p)
	}
	if len(imgs) == 0 && len(notes) == 0 {
		return nil
	}
	parts := []llm.Part{llm.TextPart(text)}
	for _, n := range notes {
		parts = append(parts, llm.TextPart(n))
	}
	return append(parts, imgs...)
}

// viewImage serves read_file/view_image for an image: it queues the prepared
// image for the next model call and returns a short text for the tool result.
// handled=false means the file is not an image (use the normal read_file).
func (a *Agent) viewImage(ctx context.Context, r *run, fileID string) (text string, handled bool, err error) {
	if a.cfg.Files == nil || !files.ValidID(fileID) {
		return "", false, nil
	}
	f, data, gerr := a.cfg.Files.Get(ctx, r.in.Task.UserID, fileID)
	if gerr != nil {
		if errors.Is(gerr, files.ErrNotFound) {
			return "", true, errors.New("no such file")
		}
		return "", false, nil
	}
	if isAVFile(f) && !isImageFile(f) {
		return "this is an audio/video file, not text; use transcribe_audio with file_id " + fileID + " to get the spoken text", true, nil
	}
	if !isImageFile(f) {
		return "", false, nil
	}
	if r.noVision {
		return "this model can't see images; tell the user to pick a vision model", true, nil
	}
	p, perr := r.images.Add(data)
	if perr != nil {
		return "", true, fmt.Errorf("cannot view the image: %w", perr)
	}
	r.pending = append(r.pending, p)
	return "image attached for you to view", true, nil
}

// stripImages replaces image parts with a short text note.
func stripImages(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, len(msgs))
	for i, m := range msgs {
		if len(m.Parts) > 0 {
			var texts []string
			for _, p := range m.Parts {
				if p.Type == "text" && p.Text != "" {
					texts = append(texts, p.Text)
				}
			}
			texts = append(texts, "[image omitted: the model cannot see images]")
			m.Content = strings.Join(texts, "\n")
			m.Parts = nil
		}
		out[i] = m
	}
	return out
}

// visionRejected reports whether err looks like a provider refusing image input.
func visionRejected(err error) bool {
	var le *llm.Error
	if !errors.As(err, &le) || (le.Status != 400 && le.Status != 422 && le.Status != 415) {
		return false
	}
	l := strings.ToLower(le.Message)
	for _, k := range []string{"image", "vision", "multimodal", "multi-modal", "modalit"} {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

// viewImageSpec is the view_image tool (handled by the agent itself).
var viewImageSpec = llm.Tool{
	Name:        "view_image",
	Description: "Look at an image file (png, jpeg, gif, webp, bmp, tiff) by its file_id. The image is attached to your next turn so you can see it.",
	Parameters:  []byte(`{"type":"object","properties":{"file_id":{"type":"string"}},"required":["file_id"]}`),
}
