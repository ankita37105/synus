package transcribe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ToolName is the model-facing tool name.
const ToolName = "transcribe_audio"

// Spec describes a tool; its shape mirrors llm.Tool so wiring is a copy.
type Spec struct {
	Name, Description string
	Parameters        json.RawMessage
}

// Tool returns the transcribe_audio tool spec.
func Tool() Spec {
	return Spec{
		Name: ToolName,
		Description: "Transcribe speech from an attached audio or video file (mp3, mp4, m4a, wav, webm, ogg, flac, mpeg; max 25 MB) " +
			"to text, using the user's own OpenAI or Groq key. Use it when the user attaches a recording, voice note, meeting or video.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"file_id":{"type":"string","description":"ID of the attached audio or video file"}},"required":["file_id"],"additionalProperties":false}`),
	}
}

// FileLoader fetches an attached file's name, MIME type and bytes by ID.
type FileLoader func(ctx context.Context, fileID string) (name, mime string, data []byte, err error)

// ProviderResolver returns the user's transcription-capable provider, or
// ErrNoProvider when their key cannot transcribe.
type ProviderResolver func(ctx context.Context) (Provider, error)

// Run executes a transcribe_audio call (args is the model's JSON arguments)
// and returns text suitable as a tool result. Errors are user-presentable.
func Run(ctx context.Context, args json.RawMessage, load FileLoader, resolve ProviderResolver) (string, error) {
	var a struct {
		FileID string `json:"file_id"`
	}
	if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.FileID) == "" {
		return "", errors.New("file_id is required")
	}
	if load == nil || resolve == nil {
		return "", errors.New("transcription is not configured")
	}
	p, err := resolve(ctx)
	if err != nil {
		return "", err
	}
	name, mime, data, err := load(ctx, a.FileID)
	if err != nil {
		return "", fmt.Errorf("loading file: %w", err)
	}
	r, err := Transcribe(ctx, p, name, mime, data)
	if err != nil {
		return "", err
	}
	var hdr []string
	if r.Language != "" {
		hdr = append(hdr, "language: "+r.Language)
	}
	if r.Duration > 0 {
		hdr = append(hdr, fmt.Sprintf("duration: %.0fs", r.Duration))
	}
	if len(hdr) == 0 {
		return r.Text, nil
	}
	return "[" + strings.Join(hdr, ", ") + "]\n" + r.Text, nil
}
