package orch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/wire"
)

// ---- fakes & fixtures ----

type sent struct {
	node, typ string
	data      json.RawMessage
}

type fakeLink struct {
	mu     sync.Mutex
	online map[string]bool
	frames []sent
	dones  []func(linkhub.Ack, error)
	events []sent // Emit calls: node = thread id, typ = kind
}

func newFakeLink() *fakeLink { return &fakeLink{online: map[string]bool{}} }

func (f *fakeLink) IsOnline(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.online[id]
}

func (f *fakeLink) setOnline(id string, on bool) {
	f.mu.Lock()
	f.online[id] = on
	f.mu.Unlock()
}

func (f *fakeLink) record(node, typ string, data any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online[node] {
		return linkhub.ErrOffline
	}
	raw, _ := json.Marshal(data)
	f.frames = append(f.frames, sent{node, typ, raw})
	return nil
}

func (f *fakeLink) Send(_ context.Context, node, typ string, data any) error {
	return f.record(node, typ, data)
}

func (f *fakeLink) RequestAsync(node, typ string, data any, _ time.Duration, done func(linkhub.Ack, error)) error {
	if err := f.record(node, typ, data); err != nil {
		return err
	}
	f.mu.Lock()
	f.dones = append(f.dones, done)
	f.mu.Unlock()
	return nil
}

func (f *fakeLink) Emit(_ context.Context, _, thread, kind string, payload any) {
	raw, _ := json.Marshal(payload)
	f.mu.Lock()
	f.events = append(f.events, sent{thread, kind, raw})
	f.mu.Unlock()
}

func (f *fakeLink) of(node, typ string) []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []json.RawMessage
	for _, s := range f.frames {
		if s.node == node && s.typ == typ {
			out = append(out, s.data)
		}
	}
	return out
}

func (f *fakeLink) count(typ string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.frames {
		if s.typ == typ {
			n++
		}
	}
	return n
}

type env struct {
	t    *testing.T
	st   contracts.Store
	link *fakeLink
	o    *Orch
	user string
	ctx  context.Context
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return newEnvWith(t, st)
}

func newEnvWith(t *testing.T, st contracts.Store) *env {
	t.Helper()
	link := newFakeLink()
	o := New(st, link, nil)
	o.SummaryGrace = 50 * time.Millisecond
	t.Cleanup(func() { o.Close(); st.Close() })
	e := &env{t: t, st: st, link: link, o: o, ctx: context.Background()}
	e.user = e.newUser("u@example.com")
	return e
}

func (e *env) newUser(email string) string {
	u, err := e.st.CreateUser(e.ctx, email, "N", "h")
	if err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

type nodeOpt struct {
	cpu         float64
	memPct      float64 // of 4096 MB
	diskUsed    float64 // of 100 GB
	offline     bool
	noKey       bool
	noDefModel  bool
	user        string
	notReported bool
}

func (e *env) node(name string, opt nodeOpt) contracts.Node {
	e.t.Helper()
	uid := opt.user
	if uid == "" {
		uid = e.user
	}
	n, err := e.st.CreateNode(e.ctx, contracts.Node{UserID: uid, Name: name, Status: contracts.NodeStatusOnline, PubKey: "pk-" + name})
	if err != nil {
		e.t.Fatal(err)
	}
	if !opt.notReported {
		res := contracts.NodeResources{CPUPct: opt.cpu, MemTotalMB: 4096, MemUsedMB: int64(opt.memPct / 100 * 4096), DiskTotalGB: 100, DiskUsedGB: opt.diskUsed}
		if n, err = e.st.UpdateNode(e.ctx, uid, n.ID, contracts.NodePatch{Resources: &res}); err != nil {
			e.t.Fatal(err)
		}
	}
	if !opt.noKey {
		meta := json.RawMessage(fmt.Sprintf(`{"default_model":"model-%s"}`, name))
		if opt.noDefModel {
			meta = json.RawMessage(`{}`)
		}
		sid := "sec-" + name
		if _, err := e.st.CreateSecret(e.ctx, contracts.Secret{ID: sid, UserID: uid, Kind: "model", Label: name, Meta: meta}, map[string]string{n.ID: "sealed"}); err != nil {
			e.t.Fatal(err)
		}
		if err := e.st.AckSecret(e.ctx, uid, n.ID, sid, true, ""); err != nil {
			e.t.Fatal(err)
		}
	}
	e.link.setOnline(n.ID, !opt.offline)
	return n
}

func (e *env) project(name, slug, node string) contracts.Project {
	e.t.Helper()
	p, err := e.st.CreateProject(e.ctx, contracts.Project{UserID: e.user, Name: name, Slug: slug, NodeID: node})
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// chat creates a queued task with its user message, like POST /messages does.
func (e *env) chat(node contracts.Node, project, content string) contracts.Task {
	e.t.Helper()
	th, err := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t", ProjectID: project})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.chatIn(th, node, project, content)
}

func (e *env) chatIn(th contracts.Thread, node contracts.Node, project, content string) contracts.Task {
	e.t.Helper()
	task, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th.ID, NodeID: node.ID, Title: TaskTitle(content),
		Status: contracts.TaskQueued, Mode: "fast", Model: "model-" + node.Name, ProjectID: project, ModelSecretID: "sec-" + node.Name})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SaveMessage(e.ctx, e.user, contracts.Message{ID: "m-" + task.ID, ThreadID: th.ID, Role: "user", Content: content, TaskID: task.ID, CreatedAt: time.Now().UTC()}); err != nil {
		e.t.Fatal(err)
	}
	return task
}

func (e *env) task(id string) contracts.Task {
	e.t.Helper()
	t, err := e.st.GetTask(e.ctx, e.user, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

// finish makes a task reach a final state the way a node's task_update does.
func (e *env) finish(id, status string) contracts.Task {
	e.t.Helper()
	now := time.Now().UTC()
	t, err := e.st.UpdateTask(e.ctx, e.user, id, contracts.TaskPatch{Status: &status, FinishedAt: &now})
	if err != nil {
		e.t.Fatal(err)
	}
	e.o.TaskFinished(e.ctx, e.user, t)
	return t
}

func eventually(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func runOf(t *testing.T, raw json.RawMessage) wire.RunData {
	t.Helper()
	var r wire.RunData
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func asErr(t *testing.T, err error) *Error {
	t.Helper()
	var oe *Error
	if !errors.As(err, &oe) {
		t.Fatalf("error %v is not an *orch.Error", err)
	}
	return oe
}

// ---- server selection ----

func TestLoadScoreAndHealth(t *testing.T) {
	r := contracts.NodeResources{CPUPct: 40, MemUsedMB: 2048, MemTotalMB: 4096, DiskUsedGB: 10, DiskTotalGB: 100}
	if got := LoadScore(r, 2); got != 2*30+40*0.5+50*0.5 {
		t.Fatalf("score = %v, want 105", got)
	}
	if got := LoadScore(contracts.NodeResources{}, 0); got != 0 {
		t.Fatalf("unreported node score = %v", got)
	}
	for _, c := range []struct {
		name string
		r    contracts.NodeResources
		ok   bool
	}{
		{"fine", r, true},
		{"unreported", contracts.NodeResources{}, true},
		{"disk free 1.9GB", contracts.NodeResources{DiskUsedGB: 98.1, DiskTotalGB: 100}, false},
		{"disk free exactly 2GB", contracts.NodeResources{DiskUsedGB: 98, DiskTotalGB: 100}, true},
		{"mem exactly 90%", contracts.NodeResources{MemUsedMB: 900, MemTotalMB: 1000}, true},
		{"mem 90.1%", contracts.NodeResources{MemUsedMB: 901, MemTotalMB: 1000}, false},
	} {
		if got := Healthy(c.r); got != c.ok {
			t.Errorf("%s: Healthy = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestResolveServer_AutoPicksLeastLoadedHealthy(t *testing.T) { scenarioAutoPick(t, newEnv(t)) }

func scenarioAutoPick(t *testing.T, e *env) {
	a := e.node("a", nodeOpt{cpu: 10, memPct: 20}) // score 15
	b := e.node("b", nodeOpt{cpu: 50, memPct: 50}) // score 50
	e.node("off", nodeOpt{offline: true})          // would win, but offline
	e.node("disk", nodeOpt{diskUsed: 99})          // < 2 GB free
	e.node("mem", nodeOpt{memPct: 95})             // > 90% memory
	e.node("nokey", nodeOpt{noKey: true})          // no acked model key

	pick := func() contracts.Node {
		t.Helper()
		r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto"})
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if r.Secret.ID != "sec-"+r.Node.Name || r.Model != "model-"+r.Node.Name {
			t.Fatalf("secret/model = %s / %s for node %s", r.Secret.ID, r.Model, r.Node.Name)
		}
		return r.Node
	}
	if n := pick(); n.ID != a.ID {
		t.Fatalf("picked %s, want a", n.Name)
	}
	// Each running task costs 30 points: one is still cheaper than b (45 < 50), two are not.
	mk := func() {
		if _, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: "x", NodeID: a.ID, Status: contracts.TaskRunning}); err != nil {
			t.Fatal(err)
		}
	}
	mk()
	if n := pick(); n.ID != a.ID {
		t.Fatalf("with 1 running task picked %s, want a (45 < 50)", n.Name)
	}
	mk()
	if n := pick(); n.ID != b.ID {
		t.Fatalf("with 2 running tasks picked %s, want b (75 > 50)", n.Name)
	}
	// "" behaves like auto when there is no thread server and no project.
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user}); err != nil || r.Node.ID != b.ID {
		t.Fatalf("empty node_id = %v %v", r.Node.Name, err)
	}
}

func TestResolveServer_NoServerAvailable(t *testing.T) {
	e := newEnv(t)
	check := func(what string) {
		t.Helper()
		_, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto"})
		oe := asErr(t, err)
		if oe.Status != 409 || oe.Code != "no_server_available" || oe.Message != "Connect a server in Settings → Servers" {
			t.Fatalf("%s: %+v", what, oe)
		}
	}
	check("no servers at all")
	e.node("off", nodeOpt{offline: true})
	checkNotReady := func(what, reason string) {
		t.Helper()
		_, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto"})
		oe := asErr(t, err)
		if oe.Status != 409 || oe.Code != "no_server_ready" || oe.NoServer == nil || oe.NoServer.Reason != reason {
			t.Fatalf("%s: %+v / %+v", what, oe, oe.NoServer)
		}
	}
	checkNotReady("only an offline server", "offline")
	nk := e.node("nokey", nodeOpt{noKey: true}) // offline is not the closest: the key is
	e.link.setOnline(nk.ID, true)
	checkNotReady("only a server without a key", "no_model_key")
	// Another user's healthy server never counts.
	other := e.newUser("o@example.com")
	e.node("theirs", nodeOpt{user: other})
	checkNotReady("someone else's server is ignored", "no_model_key")
}

func TestResolveServer_ExplicitAndThreadNode(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{cpu: 90})
	e.node("b", nodeOpt{cpu: 1})
	pend, _ := e.st.CreateNode(e.ctx, contracts.Node{UserID: e.user, Name: "pending", Status: contracts.NodeStatusInstalling})
	off := e.node("off", nodeOpt{offline: true})
	nokey := e.node("nokey", nodeOpt{noKey: true})
	other := e.newUser("o@example.com")
	theirs := e.node("theirs", nodeOpt{user: other})

	// Explicit node wins over a lighter one; a thread node is used when none is given.
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: a.ID}); err != nil || r.Node.ID != a.ID {
		t.Fatalf("explicit = %v %v", r.Node.Name, err)
	}
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, ThreadNodeID: a.ID}); err != nil || r.Node.ID != a.ID {
		t.Fatalf("thread node = %v %v", r.Node.Name, err)
	}
	// "auto" respects the thread server too (no drifting between servers).
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", ThreadNodeID: a.ID}); err != nil || r.Node.ID != a.ID {
		t.Fatalf("auto over thread node = %v %v", r.Node.Name, err)
	}
	for _, c := range []struct {
		in     ResolveIn
		status int
		code   string
	}{
		{ResolveIn{NodeID: "nope"}, 404, "node_not_found"},
		{ResolveIn{NodeID: theirs.ID}, 404, "node_not_found"},
		{ResolveIn{NodeID: pend.ID}, 409, "node_not_ready"},
		{ResolveIn{NodeID: off.ID}, 409, "node_offline"},
		{ResolveIn{NodeID: nokey.ID}, 400, "no_model"},
		{ResolveIn{NodeID: a.ID, SecretID: "sec-b"}, 400, "model_not_on_node"},
		{ResolveIn{NodeID: a.ID, SecretID: "missing"}, 404, "secret_not_found"},
		{ResolveIn{NodeID: strings.Repeat("x", 200)}, 400, "invalid_node_id"},
	} {
		c.in.UserID = e.user
		_, err := e.o.ResolveServer(e.ctx, c.in)
		if oe := asErr(t, err); oe.Status != c.status || oe.Code != c.code {
			t.Errorf("%+v: got %d %s, want %d %s", c.in, oe.Status, oe.Code, c.status, c.code)
		}
	}
	// A requested model overrides the key's default; no default and none requested is an error.
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: a.ID, Model: "gpt-x"}); err != nil || r.Model != "gpt-x" {
		t.Fatalf("model override = %q %v", r.Model, err)
	}
	nd := e.node("nodef", nodeOpt{noDefModel: true})
	if _, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: nd.ID}); asErr(t, err).Code != "model_required" {
		t.Fatalf("no model: %v", err)
	}
}

func TestResolveServer_ProjectPinning(t *testing.T) { scenarioPinning(t, newEnv(t)) }

func scenarioPinning(t *testing.T, e *env) {
	a := e.node("a", nodeOpt{cpu: 80})
	b := e.node("b", nodeOpt{cpu: 5})
	p := e.project("P", "p", "")

	// Unpinned project + auto: best server, and the choice sticks.
	r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", Project: &p})
	if err != nil || r.Node.ID != b.ID || r.Project == nil || r.Project.NodeID != b.ID {
		t.Fatalf("first task = %v %+v %v", r.Node.Name, r.Project, err)
	}
	pinned, _ := e.st.GetProject(e.ctx, e.user, p.ID)
	if pinned.NodeID != b.ID {
		t.Fatalf("project not pinned: %+v", pinned)
	}
	// b becomes the busier server; the pinned project still goes to b.
	for i := 0; i < 3; i++ {
		e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: "x", NodeID: b.ID, Status: contracts.TaskRunning})
	}
	for _, nodeID := range []string{"", "auto", b.ID} {
		if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: nodeID, Project: &pinned}); err != nil || r.Node.ID != b.ID {
			t.Fatalf("pinned project with node_id %q = %v %v", nodeID, r.Node.Name, err)
		}
	}
	// A different explicit server would split the project over two machines.
	_, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: a.ID, Project: &pinned})
	if oe := asErr(t, err); oe.Status != 409 || oe.Code != "project_pinned" {
		t.Fatalf("explicit other server: %+v", oe)
	}
	// The pinned server being offline is an error, never a silent move.
	e.link.setOnline(b.ID, false)
	_, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", Project: &pinned})
	if oe := asErr(t, err); oe.Code != "node_offline" {
		t.Fatalf("pinned offline: %+v", oe)
	}

	// An explicit server pins an unpinned project too.
	p2 := e.project("Q", "q", "")
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: a.ID, Project: &p2}); err != nil || r.Project.NodeID != a.ID {
		t.Fatalf("explicit pin = %+v %v", r.Project, err)
	}
	// A failed resolve (no model) must not pin.
	nd := e.node("nodef", nodeOpt{noDefModel: true})
	p3 := e.project("R", "r", "")
	if _, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: nd.ID, Project: &p3}); err == nil {
		t.Fatal("want model_required")
	}
	if got, _ := e.st.GetProject(e.ctx, e.user, p3.ID); got.NodeID != "" {
		t.Fatalf("a failed resolve pinned the project to %s", got.NodeID)
	}
	// A concurrent first task that pinned another server wins.
	p4 := e.project("S", "s", "")
	if _, err := e.st.PinProjectNode(e.ctx, e.user, p4.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	c := e.node("c", nodeOpt{cpu: 0})                                                          // the lightest server: what auto would pick
	r, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", Project: &p4}) // stale copy: still unpinned
	if err != nil || r.Node.ID != a.ID || r.Project.NodeID != a.ID || r.Node.ID == c.ID {
		t.Fatalf("race loser = %v %+v %v", r.Node.Name, r.Project, err)
	}
}
