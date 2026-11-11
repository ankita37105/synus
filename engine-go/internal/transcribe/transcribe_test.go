package transcribe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const key = "sk-secret-123456"

type got struct {
	auth, model, format, filename string
	file                          []byte
	path                          string
}

func fake(t *testing.T, h func(g got, w http.ResponseWriter)) (*httptest.Server, *[]got) {
	var calls []got
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			t.Errorf("not multipart: %v", err)
		}
		g := got{auth: r.Header.Get("Authorization"), model: r.FormValue("model"), format: r.FormValue("response_format"), path: r.URL.Path}
		if f, fh, err := r.FormFile("file"); err == nil {
			g.filename = fh.Filename
			g.file, _ = io.ReadAll(f)
		}
		calls = append(calls, g)
		h(g, w)
	}))
	t.Cleanup(s.Close)
	return s, &calls
}

func ok(w http.ResponseWriter) {
	_, _ = w.Write([]byte(`{"text":" hello world ","language":"english","duration":3.5}`))
}

func TestShapeAndAuth(t *testing.T) {
	s, calls := fake(t, func(g got, w http.ResponseWriter) { ok(w) })
	p := Provider{Name: "groq", BaseURL: s.URL + "/openai/v1", APIKey: key, HTTPClient: s.Client()}
	r, err := Transcribe(context.Background(), p, "a.MP3", "audio/mpeg", []byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "hello world" || r.Language != "english" || r.Duration != 3.5 {
		t.Fatalf("%+v", r)
	}
	g := (*calls)[0]
	if g.auth != "Bearer "+key || g.model != "whisper-large-v3-turbo" || g.format != "verbose_json" ||
		g.filename != "audio.mp3" || string(g.file) != "abc" || g.path != "/openai/v1/audio/transcriptions" {
		t.Fatalf("%+v", g)
	}
}

func TestOpenAIFallback(t *testing.T) {
	for _, code := range []int{400, 404} {
		s, calls := fake(t, func(g got, w http.ResponseWriter) {
			if g.model == "gpt-4o-mini-transcribe" {
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"error":"nope"}`))
				return
			}
			ok(w)
		})
		p := Provider{Name: "openai", BaseURL: s.URL + "/v1", APIKey: key, HTTPClient: s.Client()}
		if _, err := Transcribe(context.Background(), p, "a.wav", "audio/wav", []byte("x")); err != nil {
			t.Fatal(err)
		}
		c := *calls
		if len(c) != 2 || c[0].format != "json" || c[1].model != "whisper-1" || c[1].format != "verbose_json" {
			t.Fatalf("%d: %+v", code, c)
		}
	}
}

func TestExplicitModelNoFallback(t *testing.T) {
	s, calls := fake(t, func(g got, w http.ResponseWriter) { w.WriteHeader(404) })
	p := Provider{Name: "openai", Model: "my-model", BaseURL: s.URL + "/v1", APIKey: key, HTTPClient: s.Client()}
	if _, err := Transcribe(context.Background(), p, "a.wav", "", []byte("x")); err == nil || len(*calls) != 1 {
		t.Fatalf("err=%v calls=%d", err, len(*calls))
	}
}

func TestCustomDefaultsAndBasePath(t *testing.T) {
	s, calls := fake(t, func(g got, w http.ResponseWriter) { ok(w) })
	p := Provider{Name: "custom", BaseURL: s.URL, APIKey: key, HTTPClient: s.Client()}
	if _, err := Transcribe(context.Background(), p, "v", "audio/ogg", []byte("x")); err != nil {
		t.Fatal(err)
	}
	g := (*calls)[0]
	if g.path != "/v1/audio/transcriptions" || g.model != "whisper-1" || g.filename != "audio.ogg" {
		t.Fatalf("%+v", g)
	}
	if _, err := Transcribe(context.Background(), Provider{Name: "custom", APIKey: key}, "a.mp3", "", []byte("x")); !errors.Is(err, ErrNoProvider) {
		t.Fatal(err)
	}
}

func TestSizeCapAndFormat(t *testing.T) {
	s, calls := fake(t, func(g got, w http.ResponseWriter) { ok(w) })
	p := Provider{Name: "openai", BaseURL: s.URL + "/v1", APIKey: key, HTTPClient: s.Client()}
	if _, err := Transcribe(context.Background(), p, "a.mp3", "", make([]byte, MaxBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := Transcribe(context.Background(), p, "a.mp3", "", make([]byte, MaxBytes)); err != nil {
		t.Fatalf("exactly at cap should pass: %v", err)
	}
	if _, err := Transcribe(context.Background(), p, "a.mkv", "video/x-matroska", []byte("x")); !errors.Is(err, ErrFormat) {
		t.Fatal(err)
	}
	if _, err := Transcribe(context.Background(), p, "a.mp3", "", nil); err == nil {
		t.Fatal("empty should fail")
	}
	if len(*calls) != 1 {
		t.Fatalf("calls=%d", len(*calls))
	}
}

func TestVideoRejected(t *testing.T) {
	s, _ := fake(t, func(g got, w http.ResponseWriter) { w.WriteHeader(400); _, _ = w.Write([]byte("bad file")) })
	p := Provider{Name: "groq", BaseURL: s.URL + "/v1", APIKey: key, HTTPClient: s.Client()}
	_, err := Transcribe(context.Background(), p, "clip.mp4", "video/mp4", []byte("x"))
	if !errors.Is(err, ErrVideoAudio) || !strings.Contains(err.Error(), "can't read this video's audio") {
		t.Fatal(err)
	}
	_, err = Transcribe(context.Background(), p, "clip.m4a", "audio/mp4", []byte("x"))
	if err == nil || errors.Is(err, ErrVideoAudio) {
		t.Fatal(err)
	}
}

func TestErrorRedaction(t *testing.T) {
	s, _ := fake(t, func(g got, w http.ResponseWriter) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"Incorrect API key provided: ` + key + `"}`))
	})
	p := Provider{Name: "groq", BaseURL: s.URL + "/v1", APIKey: key, HTTPClient: s.Client()}
	_, err := Transcribe(context.Background(), p, "a.mp3", "", []byte("x"))
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "401") {
		t.Fatal(err)
	}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("dial with " + key) })
	p.HTTPClient = &http.Client{Transport: rt}
	_, err = Transcribe(context.Background(), p, "a.mp3", "", []byte("x"))
	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatal(err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGuardedDefaults(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "")
	for _, b := range []string{"http://example.com", "https://localhost", "https://127.0.0.1", "https://169.254.169.254", "https://u:p@example.com"} {
		_, err := Transcribe(context.Background(), Provider{Name: "custom", BaseURL: b, APIKey: key}, "a.mp3", "", []byte("x"))
		if err == nil {
			t.Fatalf("%s should be refused", b)
		}
	}
	if guardControl("tcp", "10.0.0.1:443", nil) == nil || guardControl("tcp", "8.8.8.8:443", nil) != nil {
		t.Fatal("guardControl")
	}
}

func TestNoRedirect(t *testing.T) {
	hit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer target.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	p := Provider{Name: "custom", BaseURL: s.URL, APIKey: key}
	_, err := Transcribe(context.Background(), p, "a.mp3", "", []byte("x"))
	if err == nil || hit {
		t.Fatalf("err=%v hit=%v", err, hit)
	}
}

func TestSupportedAndTool(t *testing.T) {
	if !Supported("openai") || !Supported("Groq") || Supported("anthropic") {
		t.Fatal("Supported")
	}
	sp := Tool()
	var m map[string]any
	if sp.Name != "transcribe_audio" || json.Unmarshal(sp.Parameters, &m) != nil || m["required"].([]any)[0] != "file_id" {
		t.Fatalf("%+v", sp)
	}
}

func TestRun(t *testing.T) {
	s, _ := fake(t, func(g got, w http.ResponseWriter) { ok(w) })
	res := func(context.Context) (Provider, error) {
		return Provider{Name: "openai", BaseURL: s.URL + "/v1", APIKey: key, HTTPClient: s.Client()}, nil
	}
	load := func(_ context.Context, id string) (string, string, []byte, error) {
		if id != "f1" {
			return "", "", nil, errors.New("missing")
		}
		return "m.m4a", "audio/mp4", []byte("zz"), nil
	}
	out, err := Run(context.Background(), json.RawMessage(`{"file_id":"f1"}`), load, res)
	if err != nil || !strings.Contains(out, "hello world") || !strings.Contains(out, "english") {
		t.Fatalf("%q %v", out, err)
	}
	if _, err := Run(context.Background(), json.RawMessage(`{}`), load, res); err == nil {
		t.Fatal("want file_id error")
	}
	if _, err := Run(context.Background(), json.RawMessage(`{"file_id":"zz"}`), load, res); err == nil {
		t.Fatal("want load error")
	}
	_, err = Run(context.Background(), json.RawMessage(`{"file_id":"f1"}`), load,
		func(context.Context) (Provider, error) { return Provider{}, ErrNoProvider })
	if !errors.Is(err, ErrNoProvider) {
		t.Fatal(err)
	}
}
