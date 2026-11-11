package cloudagent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/transcribe"
)

// transcribeTimeout bounds one transcription (uploads are up to 25 MB).
const transcribeTimeout = 4 * time.Minute

// noTranscribeKeyMsg is what the user and model see when no key can transcribe.
const noTranscribeKeyMsg = "Add an OpenAI or Groq key in Settings → Models to transcribe audio"

// TranscribeResolver picks the transcription provider for a user. preferred is
// the model secret used for the current run ("" if unknown); it is chosen when
// it can transcribe, otherwise the first key that can. It returns
// transcribe.ErrNoProvider when none can.
type TranscribeResolver func(ctx context.Context, userID, preferred string) (transcribe.Provider, error)

var avExts = map[string]bool{
	".mp3": true, ".mp4": true, ".m4a": true, ".wav": true, ".webm": true, ".ogg": true, ".oga": true,
	".flac": true, ".mpeg": true, ".mpga": true, ".aac": true, ".opus": true, ".mov": true, ".mkv": true,
	".avi": true, ".wma": true,
}

func avName(name string) bool { return avExts[strings.ToLower(filepath.Ext(name))] }

// isAVFile guesses from metadata whether a stored file is audio or video.
func isAVFile(f files.File) bool {
	m := strings.ToLower(f.Mime)
	return strings.HasPrefix(m, "audio/") || strings.HasPrefix(m, "video/") || avName(f.Name)
}

// transcribeTool is the transcribe_audio spec as an llm.Tool.
func transcribeTool() llm.Tool {
	s := transcribe.Tool()
	return llm.Tool{Name: s.Name, Description: s.Description, Parameters: s.Parameters}
}

// avNote tells the model it can transcribe audio/video attachments named in
// the user's message text ("" when there are none).
func avNote(text string) string {
	var names []string
	seen := map[string]bool{}
	for _, m := range attachedRe.FindAllStringSubmatch(text, -1) {
		if seen[m[2]] || !avName(m[1]) {
			continue
		}
		seen[m[2]] = true
		names = append(names, m[1])
	}
	if len(names) == 0 {
		return ""
	}
	return "\n[Note: " + strings.Join(names, ", ") + " is audio/video; you can call transcribe_audio with its file_id to get the spoken text.]"
}

// transcribeAudio runs the transcribe_audio tool. Files are read through the
// user's own scope, so another tenant's file_id is "no such file".
func (a *Agent) transcribeAudio(ctx context.Context, r *run, args json.RawMessage) (string, error) {
	uid := r.in.Task.UserID
	load := func(ctx context.Context, id string) (string, string, []byte, error) {
		if !files.ValidID(id) {
			return "", "", nil, errors.New("no such file")
		}
		f, data, err := a.cfg.Files.Get(ctx, uid, id)
		if err != nil {
			if errors.Is(err, files.ErrNotFound) {
				return "", "", nil, errors.New("no such file")
			}
			return "", "", nil, errors.New("could not read the file")
		}
		return f.Name, f.Mime, data, nil
	}
	resolve := func(ctx context.Context) (transcribe.Provider, error) {
		if a.cfg.Transcribe == nil {
			return transcribe.Provider{}, transcribe.ErrNoProvider
		}
		return a.cfg.Transcribe(ctx, uid, r.in.Task.ModelSecretID)
	}
	cctx, cancel := context.WithTimeout(ctx, transcribeTimeout)
	defer cancel()
	text, err := transcribe.Run(cctx, args, load, resolve)
	if err != nil {
		if errors.Is(err, transcribe.ErrNoProvider) {
			return "", errors.New(noTranscribeKeyMsg)
		}
		return "", errors.New(redact(err.Error()))
	}
	return text, nil
}

func transcribeHint(on bool) string {
	if !on {
		return ""
	}
	return ", and turn their audio or video attachments into text (transcribe_audio)"
}
