package cloudagent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/transcribe"
)

// fakeSTT is an injected HTTP client standing in for the transcription API.
type fakeSTT struct {
	mu    sync.Mutex
	calls int
	auth  string
	body  int
}

func (f *fakeSTT) client() *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls++
		f.auth = r.Header.Get("Authorization")
		f.body = len(b)
		f.mu.Unlock()
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"text":" hello from the recording ","language":"english","duration":3.5}`))}, nil
	})}
}

func (f *fakeSTT) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls }

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func withSTT(stt *fakeSTT, pref *string) func(*Config) {
	return func(c *Config) {
		c.Transcribe = func(_ context.Context, _, preferred string) (transcribe.Provider, error) {
			if pref != nil {
				*pref = preferred
			}
			return transcribe.Provider{Name: "openai", APIKey: "sk-test-123456789", HTTPClient: stt.client()}, nil
		}
	}
}

// runTranscribe runs one task whose model calls transcribe_audio on fileID and
// returns the tool result the model received plus the requests it saw.
func runTranscribe(t *testing.T, h *harness, prompt, fileID string) (string, []llm.Request) {
	t.Helper()
	tk := h.task(prompt)
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", "transcribe_audio", `{"file_id":"`+fileID+`"}`)}}, nil
		}
		return llm.Message{Role: "assistant", Content: "done"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	reqs := fake.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	msgs := reqs[1].Messages
	return msgs[len(msgs)-1].Content, reqs
}

func TestTranscribeAudioSuccess(t *testing.T) {
	stt := &fakeSTT{}
	h := newHarness(t, withSTT(stt, nil))
	f := h.putFile("memo.mp3", "audio/mpeg", []byte("fake-audio-bytes"))
	res, reqs := runTranscribe(t, h, "what is said?\n[Attached file: memo.mp3 (file_id: "+f.ID+")]", f.ID)
	if !strings.Contains(res, "hello from the recording") || !strings.Contains(res, "language: english") {
		t.Fatalf("tool result %q", res)
	}
	if stt.count() != 1 || stt.auth != "Bearer sk-test-123456789" {
		t.Fatalf("calls=%d auth=%q", stt.count(), stt.auth)
	}
	has := false
	for _, s := range reqs[0].Tools {
		has = has || s.Name == "transcribe_audio"
	}
	if !has {
		t.Fatal("transcribe_audio not offered")
	}
	if u := lastUser(reqs[0]); !strings.Contains(u.Content, "transcribe_audio") {
		t.Fatalf("no attachment note: %q", u.Content)
	}
}

func TestTranscribeNotOfferedWithoutFiles(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Files = nil })
	tk := h.task("hi")
	fake := answerFake("ok")
	_ = h.start(tk, fake)
	h.waitStatus(tk.ID, contracts.TaskDone)
	for _, s := range fake.requests()[0].Tools {
		if s.Name == "transcribe_audio" {
			t.Fatal("offered without file storage")
		}
	}
}

func TestTranscribePrefersRunKey(t *testing.T) {
	stt := &fakeSTT{}
	var pref string
	h := newHarness(t, withSTT(stt, &pref))
	f := h.putFile("memo.wav", "audio/wav", []byte("x"))
	tk := h.task("go")
	tk.ModelSecretID = "sec-run"
	h.agent.cfg.Transcribe = func(_ context.Context, _, preferred string) (transcribe.Provider, error) {
		pref = preferred
		return transcribe.Provider{Name: "groq", APIKey: "gsk-test", HTTPClient: stt.client()}, nil
	}
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", "transcribe_audio", `{"file_id":"`+f.ID+`"}`)}}, nil
		}
		return llm.Message{Role: "assistant", Content: "done"}, nil
	}}
	_ = h.start(tk, fake)
	h.waitStatus(tk.ID, contracts.TaskDone)
	if pref != "sec-run" {
		t.Fatalf("preferred = %q", pref)
	}
}

func TestTranscribeNoSupportedKey(t *testing.T) {
	for name, mut := range map[string]func(*Config){
		"unset": nil,
		"resolver says none": func(c *Config) {
			c.Transcribe = func(context.Context, string, string) (transcribe.Provider, error) {
				return transcribe.Provider{}, transcribe.ErrNoProvider
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, mut)
			f := h.putFile("memo.mp3", "audio/mpeg", []byte("abc"))
			res, _ := runTranscribe(t, h, "go", f.ID)
			if res != "Error: Add an OpenAI or Groq key in Settings → Models to transcribe audio" {
				t.Fatalf("tool result %q", res)
			}
		})
	}
}

// bigFiles serves an oversized file (the real store caps uploads at 20 MB,
// below the 25 MB transcription limit).
type bigFiles struct {
	files.Store
	data []byte
}

func (b bigFiles) Get(ctx context.Context, userID, id string) (files.File, []byte, error) {
	f, _, err := b.Store.Get(ctx, userID, id)
	return f, b.data, err
}

func TestTranscribeTooLarge(t *testing.T) {
	stt := &fakeSTT{}
	h := newHarness(t, withSTT(stt, nil))
	f := h.putFile("long.mp3", "audio/mpeg", []byte("small"))
	h.agent.cfg.Files = bigFiles{Store: h.fs, data: make([]byte, transcribe.MaxBytes+1)}
	res, _ := runTranscribe(t, h, "go", f.ID)
	if !strings.HasPrefix(res, "Error: ") || !strings.Contains(res, "25 MB") {
		t.Fatalf("tool result %q", res)
	}
	if stt.count() != 0 {
		t.Fatal("oversized file was uploaded")
	}
}

func TestTranscribeTenantIsolation(t *testing.T) {
	stt := &fakeSTT{}
	h := newHarness(t, withSTT(stt, nil))
	other, err := h.st.CreateUser(context.Background(), randomHex(6)+"@example.com", "B", "h")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := h.fs.Put(context.Background(), files.File{UserID: other.ID, Name: "secret.mp3", Mime: "audio/mpeg"}, []byte("private audio"))
	if err != nil {
		t.Fatal(err)
	}
	res, _ := runTranscribe(t, h, "go", theirs.ID)
	if res != "Error: loading file: no such file" {
		t.Fatalf("tool result %q", res)
	}
	if stt.count() != 0 {
		t.Fatal("another tenant's file reached the provider")
	}
}

func TestReadFileOnAudioHintsTranscribe(t *testing.T) {
	h := newHarness(t, nil)
	f := h.putFile("memo.m4a", "audio/mp4", []byte("abc"))
	tk := h.task("read it")
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if n == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c1", "read_file", `{"file_id":"`+f.ID+`"}`)}}, nil
		}
		return llm.Message{Role: "assistant", Content: "ok"}, nil
	}}
	_ = h.start(tk, fake)
	h.waitStatus(tk.ID, contracts.TaskDone)
	msgs := fake.requests()[1].Messages
	if got := msgs[len(msgs)-1].Content; !strings.Contains(got, "use transcribe_audio") {
		t.Fatalf("read_file result %q", got)
	}
}
