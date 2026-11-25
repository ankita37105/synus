package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
)

// metaKeys reveals keys with their metadata (the resolver builds the
// provider from the revealed meta).
type metaKeys struct {
	hubkeys.Service // unused methods (Forget, Put, Models) panic if called
	metas           map[string]hubkeys.Meta
	keys            map[string]string
}

func (metaKeys) Client(context.Context, string, string) (llm.Client, string, error) {
	return nil, "", errors.New("unused")
}
func (metaKeys) Default(context.Context, string) (string, bool, error) { return "", false, nil }
func (k metaKeys) Reveal(_ context.Context, _, id string) (hubkeys.Meta, string, error) {
	return k.metas[id], k.keys[id], nil
}

func transcribeReq(t *testing.T, uid, field string, data []byte, ctype string) *http.Request {
	return transcribeReqNamed(t, uid, field, "clip.webm", data, ctype)
}

func transcribeReqNamed(t *testing.T, uid, field, filename string, data []byte, ctype string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if field != "" {
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{`form-data; name="` + field + `"; filename="` + filename + `"`}
		h["Content-Type"] = []string{ctype}
		pw, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = pw.Write(data)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if uid != "" {
		req.Header.Set("Authorization", "Bearer "+tokenFor(uid))
	}
	return req
}

func TestTranscribeEndpoint(t *testing.T) {
	var gotAuth, gotFile string
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(1 << 20); err == nil {
			if f, fh, err := r.FormFile("file"); err == nil {
				b, _ := io.ReadAll(f)
				gotFile = fh.Filename + ":" + string(b)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"text": "  hello from the mic  "})
	}))
	defer prov.Close()
	old := transcribeHTTP
	transcribeHTTP = prov.Client()
	defer func() { transcribeHTTP = old }()

	st := secretsOnly{secs: []contracts.Secret{
		sec("anth", `{"storage":"hub","provider":"anthropic"}`),
		sec("oai", `{"storage":"hub","provider":"custom","base_url":"`+prov.URL+`"}`),
	}}
	keys := metaKeys{
		metas: map[string]hubkeys.Meta{"oai": {Provider: "custom", BaseURL: prov.URL}},
		keys:  map[string]string{"anth": "k-a", "oai": "k-o"},
	}
	h := New(Deps{Store: st, HubKeys: keys, TokenSecret: testSecret})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, transcribeReq(t, "u1", "audio", []byte("OggS-audio"), "audio/webm;codecs=opus"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out struct{ Text string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Text != "hello from the mic" {
		t.Fatalf("text %q", out.Text)
	}
	if gotAuth != "Bearer k-o" || !strings.HasSuffix(gotFile, ":OggS-audio") {
		t.Fatalf("provider saw auth %q file %q", gotAuth, gotFile)
	}

	// Unauthenticated.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, transcribeReq(t, "", "audio", []byte("x"), "audio/webm"))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no auth: %d", rec.Code)
	}
	// Missing field / empty recording.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, transcribeReq(t, "u1", "", nil, ""))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing field: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, transcribeReq(t, "u1", "audio", nil, "audio/webm"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty: %d", rec.Code)
	}
	// Unsupported format.
	rec = httptest.NewRecorder()
	req := transcribeReqNamed(t, "u1", "audio", "notes.txt", []byte("x"), "text/plain")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("format: %d %s", rec.Code, rec.Body)
	}
}

func TestTranscribeNoKey(t *testing.T) {
	st := secretsOnly{secs: []contracts.Secret{sec("anth", `{"storage":"hub","provider":"anthropic"}`)}}
	h := New(Deps{Store: st, HubKeys: metaKeys{keys: map[string]string{"anth": "k"}}, TokenSecret: testSecret})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, transcribeReq(t, "u1", "audio", []byte("x"), "audio/webm"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "OpenAI or Groq key") {
		t.Fatalf("no key: %d %s", rec.Code, rec.Body)
	}
	// No key resolver at all (no HubKeys).
	h = New(Deps{Store: st, TokenSecret: testSecret})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, transcribeReq(t, "u1", "audio", []byte("x"), "audio/webm"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("no resolver: %d %s", rec.Code, rec.Body)
	}
}
