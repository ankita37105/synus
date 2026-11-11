package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/tools"
)

// ---- fakes ----

type scriptLLM struct {
	mu     sync.Mutex
	n      int
	script func(n int, req llm.Request) (llm.Message, error)
}

func (s *scriptLLM) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	s.mu.Lock()
	s.n++
	n := s.n
	s.mu.Unlock()
	m, err := s.script(n, req)
	if err == nil && m.Content != "" {
		_ = onDelta(llm.Delta{Text: m.Content})
	}
	return m, llm.Usage{}, err
}

func (s *scriptLLM) ListModels(context.Context) ([]string, error) { return nil, nil }

// blockLLM waits for ctx (a stop) and counts how many runs started.
type blockLLM struct{ started chan struct{} }

func (b *blockLLM) Stream(ctx context.Context, _ llm.Request, _ func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	b.started <- struct{}{}
	<-ctx.Done()
	return llm.Message{}, llm.Usage{}, ctx.Err()
}
func (b *blockLLM) ListModels(context.Context) ([]string, error) { return nil, nil }

// fakeKeys is a hubkeys.Service backed by one client.
type fakeKeys struct {
	mu     sync.Mutex
	client llm.Client
	none   bool // user has no hub-stored key
	model  string
}

func (f *fakeKeys) setNone(v bool)    { f.mu.Lock(); f.none = v; f.mu.Unlock() }
func (f *fakeKeys) setModel(m string) { f.mu.Lock(); f.model = m; f.mu.Unlock() }

func (f *fakeKeys) Client(_ context.Context, _, secretID string) (llm.Client, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if secretID != "sec1" {
		return nil, "", hubkeys.ErrNotHubSecret
	}
	return f.client, f.model, nil
}

func (f *fakeKeys) Default(context.Context, string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.none {
		return "", false, nil
	}
	return "sec1", true, nil
}
func (f *fakeKeys) Put(context.Context, string, string, string) error        { return nil }
func (f *fakeKeys) Models(context.Context, string, string) ([]string, error) { return nil, nil }
func (f *fakeKeys) Forget(string)                                            {}

var _ hubkeys.Service = (*fakeKeys)(nil)

func cloudE2E(t *testing.T, keys *fakeKeys, quota int64) *e2e {
	t.Helper()
	fs := files.NewFS(t.TempDir())
	if quota > 0 {
		fs.WithUserQuota(quota)
	}
	return newE2E(t, e2eOpts{tweak: func(d *Deps) {
		d.Files = fs
		if keys != nil {
			d.HubKeys = keys
		}
		d.CloudTools = tools.NewSet(fs, func(string) string { return "" })
	}})
}

func (e *e2e) upload(tok, name, ctype string, content []byte, fields map[string]string) (int, map[string]any) {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	if ctype != "" {
		h.Set("Content-Type", ctype)
	}
	pw, _ := mw.CreatePart(h)
	_, _ = pw.Write(content)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m
}

func (e *e2e) download(tok, id string) (int, http.Header, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/files/"+id+"/download", nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}

func (e *e2e) taskStatus(tok, taskID string) (string, map[string]any) {
	_, m := e.do("GET", "/api/tasks", tok, nil)
	for _, x := range m["tasks"].([]any) {
		t := x.(map[string]any)
		if t["id"] == taskID {
			return t["status"].(string), t
		}
	}
	return "", nil
}

func (e *e2e) waitTask(tok, taskID string, want ...string) map[string]any {
	e.t.Helper()
	var last map[string]any
	eventually(e.t, "task "+taskID+" status "+strings.Join(want, "/"), func() bool {
		st, t := e.taskStatus(tok, taskID)
		last = t
		for _, w := range want {
			if st == w {
				return true
			}
		}
		return false
	})
	return last
}

// ---- files routes ----
