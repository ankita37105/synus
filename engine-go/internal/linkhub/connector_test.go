package linkhub

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// readPushConfig reads frames until a push_config arrives and decodes it.
func readPushConfig(t *testing.T, ws *websocket.Conn) wire.PushConfigData {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for push_config: %v", err)
		}
		var f wire.Frame
		if json.Unmarshal(b, &f) != nil || f.Type != wire.FramePushConfig {
			continue
		}
		var d wire.PushConfigData
		if err := json.Unmarshal(f.Data, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
}

type tokenLog struct {
	mu      sync.Mutex
	issued  []string
	revoked []string
	n       int
}

func (l *tokenLog) issue(_ context.Context, userID, nodeID string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n++
	tok := "tok-" + userID + "-" + nodeID + "-" + string(rune('a'+l.n))
	l.issued = append(l.issued, tok)
	return tok, nil
}

func (l *tokenLog) revoke(nodeID string) {
	l.mu.Lock()
	l.revoked = append(l.revoked, nodeID)
	l.mu.Unlock()
}

func (l *tokenLog) counts() (int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.issued), len(l.revoked)
}

func newFixtureWith(t *testing.T, opt Options) *fixture {
	t.Helper()
	f := newFixture(t, newStore(t))
	f.hub.Close()
	opt.PingEvery = time.Hour
	f.hub = New(f.st, opt)
	t.Cleanup(f.hub.Close)
	return f
}

func TestPushConfigCarriesRotatingConnectorToken(t *testing.T) {
	tl := &tokenLog{}
	f := newFixtureWith(t, Options{IssueMCPToken: tl.issue, RevokeMCPToken: tl.revoke, MCPURL: "https://hub.example/api/mcp"})
	ts := f.serve(t)

	ws := dial(t, ts)
	cfg := readPushConfig(t, ws)
	if cfg.MCP == nil || cfg.MCP.URL != "https://hub.example/api/mcp" || cfg.MCP.Token == "" {
		t.Fatalf("first push_config mcp = %+v", cfg.MCP)
	}
	first := cfg.MCP.Token
	// A rules/profile push to the online node carries the same, current token.
	f.hub.PushConfig(context.Background(), f.user.ID)
	if again := readPushConfig(t, ws); again.MCP == nil || again.MCP.Token != first {
		t.Fatalf("PushConfig mcp = %+v, want token %q", again.MCP, first)
	}
	if n, _ := tl.counts(); n != 1 {
		t.Fatalf("PushConfig must not rotate the token (issued %d)", n)
	}
	ws.CloseNow()
	waitFor(t, "node offline", func() bool { return !f.hub.IsOnline(f.node.ID) })

	ws2 := dial(t, ts)
	defer ws2.CloseNow()
	cfg2 := readPushConfig(t, ws2)
	if cfg2.MCP == nil || cfg2.MCP.Token == "" || cfg2.MCP.Token == first {
		t.Fatalf("reconnect must issue a fresh token, got %+v (first %q)", cfg2.MCP, first)
	}

	// Drop revokes.
	f.hub.Drop(f.node.ID)
	if _, r := tl.counts(); r != 1 {
		t.Fatalf("revoked %d times, want 1", r)
	}
}

func TestPushConfigWithoutConnectorsHasNoMCP(t *testing.T) {
	f := newFixtureWith(t, Options{})
	ws := dial(t, f.serve(t))
	defer ws.CloseNow()
	if cfg := readPushConfig(t, ws); cfg.MCP != nil {
		t.Fatalf("mcp = %+v with connectors off", cfg.MCP)
	}
	// Token issuer set but public URL unknown: also no mcp.
	tl := &tokenLog{}
	f2 := newFixtureWith(t, Options{IssueMCPToken: tl.issue})
	ws2 := dial(t, f2.serve(t))
	defer ws2.CloseNow()
	if cfg := readPushConfig(t, ws2); cfg.MCP != nil {
		t.Fatalf("mcp = %+v without a public URL", cfg.MCP)
	}
	if n, _ := tl.counts(); n != 0 {
		t.Fatalf("issued %d tokens without a URL", n)
	}
}

func TestIssueTokenErrorStillConnects(t *testing.T) {
	f := newFixtureWith(t, Options{
		MCPURL: "https://hub.example/api/mcp",
		IssueMCPToken: func(context.Context, string, string) (string, error) {
			return "", errors.New("boom")
		},
	})
	ws := dial(t, f.serve(t))
	defer ws.CloseNow()
	if cfg := readPushConfig(t, ws); cfg.MCP != nil {
		t.Fatalf("mcp = %+v after an issue failure", cfg.MCP)
	}
}

// fakeOrch implements Handler plus the Fail method the reconcile uses.
type fakeOrch struct {
	mu     sync.Mutex
	failed map[string]string
}

func (o *fakeOrch) TaskFinished(context.Context, string, contracts.Task) {}
func (o *fakeOrch) TaskSummary(context.Context, string, contracts.Task)  {}
func (o *fakeOrch) MessageSaved(context.Context, string, contracts.Message) {
}
func (o *fakeOrch) Delegate(context.Context, string, string, string, json.RawMessage) {}
func (o *fakeOrch) Fail(_ string, t contracts.Task, msg string) {
	o.mu.Lock()
	if o.failed == nil {
		o.failed = map[string]string{}
	}
	o.failed[t.ID] = msg
	o.mu.Unlock()
}
func (o *fakeOrch) get(id string) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	m, ok := o.failed[id]
	return m, ok
}

func (f *fixture) task(t *testing.T, status string) contracts.Task {
	t.Helper()
	th, err := f.st.CreateThread(context.Background(), f.user.ID, contracts.Thread{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.st.CreateTask(context.Background(), contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Status: status, Title: "w"})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestOfflineNodeTasksFailedAfterGrace(t *testing.T) {
	f := newFixtureWith(t, Options{OfflineGrace: 150 * time.Millisecond})
	orch := &fakeOrch{}
	f.hub.SetHandler(orch)
	running := f.task(t, contracts.TaskRunning)
	done := f.task(t, contracts.TaskDone)
	ts := f.serve(t)

	ws := dial(t, ts)
	waitFor(t, "online", func() bool { return f.hub.IsOnline(f.node.ID) })
	ws.CloseNow()
	waitFor(t, "task failed after grace", func() bool { _, ok := orch.get(running.ID); return ok })
	if msg, _ := orch.get(running.ID); msg != "server went offline" {
		t.Fatalf("message = %q", msg)
	}
	if _, ok := orch.get(done.ID); ok {
		t.Fatal("a finished task was failed")
	}
}

func TestReconnectWithinGraceKeepsTasks(t *testing.T) {
	f := newFixtureWith(t, Options{OfflineGrace: 400 * time.Millisecond})
	orch := &fakeOrch{}
	f.hub.SetHandler(orch)
	running := f.task(t, contracts.TaskRunning)
	ts := f.serve(t)

	ws := dial(t, ts)
	waitFor(t, "online", func() bool { return f.hub.IsOnline(f.node.ID) })
	ws.CloseNow()
	waitFor(t, "offline", func() bool { return !f.hub.IsOnline(f.node.ID) })
	ws2 := dial(t, ts)
	defer ws2.CloseNow()
	waitFor(t, "online again", func() bool { return f.hub.IsOnline(f.node.ID) })
	time.Sleep(700 * time.Millisecond)
	if _, ok := orch.get(running.ID); ok {
		t.Fatal("task failed although the node came back within the grace")
	}
}

func TestFlappingNodeUsesLatestDisconnectForGrace(t *testing.T) {
	f := newFixtureWith(t, Options{OfflineGrace: 500 * time.Millisecond})
	orch := &fakeOrch{}
	f.hub.SetHandler(orch)
	running := f.task(t, contracts.TaskRunning)
	ts := f.serve(t)

	ws := dial(t, ts)
	waitFor(t, "online", func() bool { return f.hub.IsOnline(f.node.ID) })
	ws.CloseNow()
	waitFor(t, "offline", func() bool { return !f.hub.IsOnline(f.node.ID) })
	time.Sleep(300 * time.Millisecond)
	ws2 := dial(t, ts)
	waitFor(t, "online again", func() bool { return f.hub.IsOnline(f.node.ID) })
	ws2.CloseNow()
	waitFor(t, "offline again", func() bool { return !f.hub.IsOnline(f.node.ID) })
	// The first timer fires at ~500ms, only ~200ms after the second disconnect.
	time.Sleep(350 * time.Millisecond)
	if _, ok := orch.get(running.ID); ok {
		t.Fatal("grace was measured from the first disconnect")
	}
	waitFor(t, "failed after the second grace", func() bool { _, ok := orch.get(running.ID); return ok })
}
