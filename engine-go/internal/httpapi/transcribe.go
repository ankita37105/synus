package httpapi

// transcribe.go: POST /api/transcribe (Phase 4 voice input). The composer's
// mic records a short clip and the hub turns it into text with the user's own
// OpenAI / Groq (or OpenAI-compatible) key, reusing internal/transcribe and
// the cloud agent's key resolver (cloud.go transcribeResolver). Nothing is
// stored: the audio lives only for the call; the text goes back to the panel,
// which puts it in the composer as editable text (never auto-sent).

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/transcribe"
)

const (
	// transcribeMax: requests per user per minute.
	transcribeMax = 20
	// transcribeCallTimeout bounds one provider call for a composer clip.
	transcribeCallTimeout = 2 * time.Minute
	noTranscribeKey       = "Add an OpenAI or Groq key in Settings → Models to transcribe audio"
)

// transcribeHTTP is the provider HTTP client (tests only; nil = guarded default).
var transcribeHTTP *http.Client

var transcribeLimiters sync.Map // *server -> Limiter

func (s *server) transcribeLimiter() Limiter {
	if l, ok := transcribeLimiters.Load(s); ok {
		return l.(Limiter)
	}
	var l Limiter
	if s.deps.NewLimiter != nil {
		l = s.deps.NewLimiter("transcribe", transcribeMax, time.Minute)
	}
	if l == nil {
		l = newRateLimiter(transcribeMax, time.Minute, loginMaxKeys)
	}
	got, _ := transcribeLimiters.LoadOrStore(s, l)
	return got.(Limiter)
}

func (s *server) registerTranscribe(mux *http.ServeMux) {
	mux.Handle("POST /api/transcribe", s.auth(http.HandlerFunc(s.handleTranscribe)))
}

// handleTranscribe reads multipart field "audio" (also accepted: "file") and
// an optional "secret_id" (preferred model key) and returns {"text": ...}.
func (s *server) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	if !s.transcribeLimiter().Allow("user:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many transcriptions; wait a minute")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, transcribe.MaxBytes+multipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_upload", "expected a multipart/form-data upload with an audio field")
		return
	}
	var (
		name, ctype, preferred string
		data                   []byte
		have                   bool
	)
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			transcribeReadErr(w, err)
			return
		}
		switch part.FormName() {
		case "secret_id":
			b, _ := io.ReadAll(io.LimitReader(part, 200))
			preferred = strings.TrimSpace(string(b))
		case "audio", "file":
			if have {
				break
			}
			name, ctype = part.FileName(), part.Header.Get("Content-Type")
			b, err := io.ReadAll(io.LimitReader(part, transcribe.MaxBytes+1))
			if err != nil {
				transcribeReadErr(w, err)
				return
			}
			if len(b) > transcribe.MaxBytes {
				writeErrCode(w, http.StatusRequestEntityTooLarge, "file_too_large", "recordings can be at most 25 MB")
				return
			}
			data, have = b, true
		}
		_ = part.Close()
	}
	if !have {
		writeErrCode(w, http.StatusBadRequest, "invalid_upload", "missing audio field")
		return
	}
	if len(data) == 0 {
		writeErrCode(w, http.StatusBadRequest, "empty_file", "the recording is empty")
		return
	}
	if name == "" {
		name = "recording"
	}
	resolve := transcribeResolver(s.deps.Store, s.deps.HubKeys, transcribeHTTP)
	if resolve == nil {
		writeErrCode(w, http.StatusBadRequest, "no_transcribe_key", noTranscribeKey)
		return
	}
	p, err := resolve(r.Context(), userID, preferred)
	if err != nil {
		if errors.Is(err, transcribe.ErrNoProvider) {
			writeErrCode(w, http.StatusBadRequest, "no_transcribe_key", noTranscribeKey)
			return
		}
		log.Printf("httpapi: transcribe resolve: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not load your model keys")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), transcribeCallTimeout)
	defer cancel()
	res, err := transcribe.Transcribe(ctx, p, name, ctype, data)
	if err != nil {
		switch {
		case errors.Is(err, transcribe.ErrFormat):
			writeErrCode(w, http.StatusBadRequest, "bad_format", err.Error())
		case errors.Is(err, transcribe.ErrTooLarge):
			writeErrCode(w, http.StatusRequestEntityTooLarge, "file_too_large", err.Error())
		case errors.Is(err, transcribe.ErrEmptyResult):
			writeErrCode(w, http.StatusUnprocessableEntity, "no_speech", "no speech was heard in the recording")
		case errors.Is(err, transcribe.ErrNoProvider):
			writeErrCode(w, http.StatusBadRequest, "no_transcribe_key", noTranscribeKey)
		default:
			// Provider errors are already key-redacted by internal/transcribe.
			writeErrCode(w, http.StatusBadGateway, "transcribe_failed", clipStr("transcription failed: "+err.Error(), 300))
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": strings.TrimSpace(res.Text), "language": res.Language, "duration": res.Duration})
}

func transcribeReadErr(w http.ResponseWriter, err error) {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		writeErrCode(w, http.StatusRequestEntityTooLarge, "file_too_large", "recordings can be at most 25 MB")
		return
	}
	writeErrCode(w, http.StatusBadRequest, "invalid_upload", "could not read the upload")
}
