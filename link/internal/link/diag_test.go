package link

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

type capSender struct {
	mu     sync.Mutex
	frames []map[string]any
}

func (c *capSender) Send(typ string, data any) error {
	b, _ := json.Marshal(data)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["_type"] = typ
	c.mu.Lock()
	c.frames = append(c.frames, m)
	c.mu.Unlock()
	return nil
}
func (c *capSender) SendFrame(f Frame, data any) error { return c.Send(f.Type, data) }
func (c *capSender) last() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.frames[len(c.frames)-1]
}

type fakeSvc struct {
	mu sync.Mutex
	n  int
}

func (s *fakeSvc) count() int { s.mu.Lock(); defer s.mu.Unlock(); return s.n }

func (s *fakeSvc) StopAgent(context.Context) error    { return nil }
func (s *fakeSvc) RestartAgent(context.Context) error { s.mu.Lock(); s.n++; s.mu.Unlock(); return nil }
func (s *fakeSvc) DisableLink(context.Context) error  { return nil }

func diagHandler() (*Handler, *capSender) {
	h := &Handler{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), LinkVersion: "9.9.9", Home: "/nonexistent-synus-home",
		AgentVersion: func() string { return "1.2.3" }, tasks: map[string]*taskState{}}
	s := &capSender{}
	h.SetSession(s)
	return h, s
}

func TestDiagnosticsRedactsAndCaps(t *testing.T) {
	old := journalCmd
	defer func() { journalCmd = old }()
	var gotUnits []string
	var umu sync.Mutex
	journalCmd = func(_ context.Context, unit string, n int) ([]byte, error) {
		umu.Lock()
		gotUnits = append(gotUnits, unit)
		umu.Unlock()
		if unit == "synus-apply.service" {
			return nil, errors.New("exit status 1")
		}
		var sb strings.Builder
		sb.WriteString("Nov 12 10:00:00 host x: Authorization: Bearer abcdefghijklmnop1234\n")
		sb.WriteString("Nov 12 10:00:01 host x: OPENAI_API_KEY=sk-proj-abcdefghijklmnopqrstuv\n")
		sb.WriteString("Nov 12 10:00:02 host x: telegram 123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw9 ok\n")
		sb.WriteString("Nov 12 10:00:03 host x: dial postgres://user:hunter2@db:5432/x\n")
		for i := 0; i < 5000; i++ {
			sb.WriteString("Nov 12 10:01:00 host x: filler line number that makes the journal long\n")
		}
		sb.WriteString("Nov 12 10:02:00 host x: LAST-LINE\n")
		return []byte(sb.String()), nil
	}
	h, s := diagHandler()
	h.handleDiagnostics(Frame{ID: "d1", Type: TypeDiagnostics, Data: json.RawMessage(`{"sections":["agent","link","apply","versions"],"lines":99999}`)})
	a := s.last()
	if a["ok"] != true {
		t.Fatalf("ack: %v", a)
	}
	secs := a["sections"].(map[string]any)
	agent := secs["agent"].(string)
	for _, leak := range []string{"abcdefghijklmnop1234", "sk-proj-abcdefghijkl", "AAHdqTcvCH1vGW", "hunter2"} {
		if strings.Contains(agent, leak) {
			t.Fatalf("leaked %q in %q", leak, agent[:200])
		}
	}
	if !strings.Contains(agent, "LAST-LINE") || !strings.Contains(agent, "[... older output cut ...]") {
		t.Fatalf("expected the newest lines kept and an older-cut marker")
	}
	if len(agent) > diagSectionCap+100 {
		t.Fatalf("section not capped: %d", len(agent))
	}
	if tr, _ := a["truncated"].([]any); len(tr) < 2 {
		t.Fatalf("truncated = %v", a["truncated"])
	}
	if !strings.Contains(secs["apply"].(string), "journal unavailable") {
		t.Fatalf("apply: %v", secs["apply"])
	}
	if !strings.Contains(secs["versions"].(string), "agent: 1.2.3") {
		t.Fatalf("versions: %v", secs["versions"])
	}
	if len(gotUnits) != 3 {
		t.Fatalf("units = %v", gotUnits)
	}
}

func TestDiagnosticsUnknownSection(t *testing.T) {
	h, s := diagHandler()
	h.handleDiagnostics(Frame{ID: "d2", Type: TypeDiagnostics, Data: json.RawMessage(`{"sections":["/etc/shadow"]}`)})
	if s.last()["ok"] != false || s.last()["code"] != CodeNotAllowed {
		t.Fatalf("%v", s.last())
	}
}

func TestRedactDiagKeepsPlainText(t *testing.T) {
	in := "agent started on port 8642 in 1.2s"
	if redactDiag(in) != in {
		t.Fatalf("changed: %q", redactDiag(in))
	}
}

func TestRestartAgentDeferredThenForced(t *testing.T) {
	h, s := diagHandler()
	svc := &fakeSvc{}
	h.Services = svc
	h.tasks["t1"] = &taskState{}
	h.handleRestartAgent(Frame{ID: "r1", Type: TypeRestartAgent})
	if s.last()["deferred"] != true || svc.count() != 0 {
		t.Fatalf("expected deferral: %v restarts=%d", s.last(), svc.count())
	}
	h.handleRestartAgent(Frame{ID: "r2", Type: TypeRestartAgent, Data: json.RawMessage(`{"force":true}`)})
	if s.last()["restarted"] != true || svc.count() != 1 {
		t.Fatalf("expected forced restart: %v", s.last())
	}
	h.mu.Lock()
	delete(h.tasks, "t1")
	h.mu.Unlock()
	h.handleRestartAgent(Frame{ID: "r3", Type: TypeRestartAgent})
	if s.last()["restarted"] != true || svc.count() != 2 {
		t.Fatalf("idle restart: %v", s.last())
	}
}
