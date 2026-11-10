package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// ---- fake gateway ----

type fakeGW struct {
	mu       sync.Mutex
	reqs     []contracts.ChatRequest
	handler  func(ctx context.Context, req contracts.ChatRequest, onDelta func(string)) error
	inFlight int32
	maxSeen  int32
}

func (f *fakeGW) Chat(ctx context.Context, req contracts.ChatRequest, onDelta func(string)) (contracts.Usage, error) {
	n := atomic.AddInt32(&f.inFlight, 1)
	for {
		m := atomic.LoadInt32(&f.maxSeen)
		if n <= m || atomic.CompareAndSwapInt32(&f.maxSeen, m, n) {
			break
		}
	}
	defer atomic.AddInt32(&f.inFlight, -1)
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	if f.handler == nil {
		return contracts.Usage{}, nil
	}
	return contracts.Usage{}, f.handler(ctx, req, onDelta)
}

func (f *fakeGW) requests() []contracts.ChatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]contracts.ChatRequest(nil), f.reqs...)
}

// taskOf extracts the goal from the final "TASK:\n..." user message.
func taskOf(req contracts.ChatRequest) string {
	last := req.Messages[len(req.Messages)-1].Content
	return strings.TrimPrefix(last, "TASK:\n")
}

// eventCollector is a concurrency-safe emit sink.
type eventCollector struct {
	mu     sync.Mutex
	events []contracts.SyncEvent
}

func (c *eventCollector) emit(e contracts.SyncEvent) {
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
}

func (c *eventCollector) statuses() []statusPayload {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []statusPayload
	for _, e := range c.events {
		if e.Kind == "status" {
			var p statusPayload
			_ = json.Unmarshal(e.Payload, &p)
			out = append(out, p)
		}
	}
	return out
}

func (c *eventCollector) deltas(nodeID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var sb strings.Builder
	for _, e := range c.events {
		if e.Kind == "subagent_delta" {
			var p deltaPayload
			_ = json.Unmarshal(e.Payload, &p)
			if p.NodeID == nodeID {
				sb.WriteString(p.Text)
			}
		}
	}
	return sb.String()
}

func finalState(c *eventCollector, id string) string {
	st := ""
	for _, p := range c.statuses() {
		if p.NodeID == id {
			st = p.State
		}
	}
	return st
}

// ---- parseDAG / extractJSONObject ----

func TestExtractJSONObject(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain", `{"a":1}`, `{"a":1}`},
		{"prose around", `Sure! {"a":1} hope that helps`, `{"a":1}`},
		{"fenced", "```json\n{\"a\":{\"b\":2}}\n```", `{"a":{"b":2}}`},
		{"brace in string", `{"a":"}{"}`, `{"a":"}{"}`},
		{"escaped quote", `{"a":"x\"}y"}`, `{"a":"x\"}y"}`},
		{"unbalanced", `{"a":1`, ""},
		{"none", `no json here`, ""},
		{"empty", ``, ""},
		{"nested", `{"a":{"b":{"c":1}}} trailing {"d":1}`, `{"a":{"b":{"c":1}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractJSONObject(tt.in); got != tt.want {
				t.Fatalf("got %q want %q", got, tt.want)
			}
		})
	}
}

func TestParseDAG(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []contracts.DAGNode
		wantErr bool
		errSub  string
	}{
		{
			name: "valid two nodes",
			raw:  `{"nodes":[{"id":"a","goal":"g1","model":"m","depends_on":[]},{"id":"b","goal":"g2","depends_on":["a"]}]}`,
			want: []contracts.DAGNode{{ID: "a", Goal: "g1", Model: "m"}, {ID: "b", Goal: "g2", DependsOn: []string{"a"}}},
		},
		{
			name: "fenced with prose",
			raw:  "Here:\n```json\n{\"nodes\":[{\"id\":\"x\",\"goal\":\"do\"}]}\n```\nthanks",
			want: []contracts.DAGNode{{ID: "x", Goal: "do"}},
		},
		{
			name: "defaults for blank id and goal, trims",
			raw:  `{"nodes":[{"id":"  ","goal":" ","model":" m "},{"id":" b ","goal":" g ","depends_on":[" ","  "]}]}`,
			want: []contracts.DAGNode{{ID: "n1", Goal: "GOAL", Model: "m"}, {ID: "b", Goal: "g"}},
		},
		{
			name: "deps cleaned",
			raw:  `{"nodes":[{"id":"a","goal":"g"},{"id":"b","goal":"g","depends_on":[" a ",""]}]}`,
			want: []contracts.DAGNode{{ID: "a", Goal: "g"}, {ID: "b", Goal: "g", DependsOn: []string{"a"}}},
		},
		{name: "no json", raw: "nope", wantErr: true, errSub: "no JSON"},
		{name: "bad json", raw: `{"nodes": [}`, wantErr: true},
		{name: "empty nodes", raw: `{"nodes":[]}`, wantErr: true, errSub: "empty DAG"},
		{name: "dup ids", raw: `{"nodes":[{"id":"a"},{"id":"a"}]}`, wantErr: true, errSub: "duplicate"},
		{name: "unknown dep", raw: `{"nodes":[{"id":"a","depends_on":["zz"]}]}`, wantErr: true, errSub: "unknown"},
		{name: "self dep", raw: `{"nodes":[{"id":"a","depends_on":["a"]}]}`, wantErr: true, errSub: "itself"},
		{name: "cycle", raw: `{"nodes":[{"id":"a","depends_on":["b"]},{"id":"b","depends_on":["a"]}]}`, wantErr: true, errSub: "cycle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := parseDAG(tt.raw, "GOAL")
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", d)
				}
				if tt.errSub != "" && !strings.Contains(err.Error(), tt.errSub) {
					t.Fatalf("error %q does not contain %q", err, tt.errSub)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(d.Nodes, tt.want) {
				t.Fatalf("got %+v want %+v", d.Nodes, tt.want)
			}
		})
	}
}

func TestValidateDAG(t *testing.T) {
	n := func(id string, deps ...string) contracts.DAGNode {
		return contracts.DAGNode{ID: id, DependsOn: deps}
	}
	tests := []struct {
		name    string
		d       contracts.DAG
		wantErr string
	}{
		{"empty", contracts.DAG{}, "no nodes"},
		{"empty id", contracts.DAG{Nodes: []contracts.DAGNode{n("")}}, "empty id"},
		{"ok diamond", contracts.DAG{Nodes: []contracts.DAGNode{n("a"), n("b", "a"), n("c", "a"), n("d", "b", "c")}}, ""},
		{"3-cycle", contracts.DAG{Nodes: []contracts.DAGNode{n("a", "c"), n("b", "a"), n("c", "b")}}, "cycle"},
		{"cycle in tail", contracts.DAG{Nodes: []contracts.DAGNode{n("r"), n("a", "r", "b"), n("b", "a")}}, "cycle"},
		{"disconnected ok", contracts.DAG{Nodes: []contracts.DAGNode{n("a"), n("b")}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDAG(tt.d)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err=%v want contains %q", err, tt.wantErr)
			}
		})
	}
}

func TestFallbackDAG(t *testing.T) {
	d := fallbackDAG("  hi  ")
	if len(d.Nodes) != 1 || d.Nodes[0].ID != "root" || d.Nodes[0].Goal != "hi" {
		t.Fatalf("bad fallback %+v", d)
	}
	if err := validateDAG(d); err != nil {
		t.Fatal(err)
	}
}

// ---- blackboard ----

func TestBlackboard(t *testing.T) {
	bb, err := newBlackboard(testCap)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.close()
	if _, ok := bb.get("missing"); ok {
		t.Fatal("expected miss")
	}
	bb.put("a", "hello")
	if v, ok := bb.get("a"); !ok || v != "hello" {
		t.Fatalf("got %q,%v", v, ok)
	}
	bb.put("a", "world")
	if v, _ := bb.get("a"); v != "world" {
		t.Fatalf("overwrite failed: %q", v)
	}
}

// TestBlackboardAllocCheap guards against sizing Ristretto's NumCounters from
// the byte budget (which allocated ~400MB per blackboard at the default cap).
func TestBlackboardAllocCheap(t *testing.T) {
	const limit = 20 << 20 // 20 MiB
	for _, capBytes := range []int64{0, defaultCacheCap, 1 << 30} {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		bb, err := newBlackboard(capBytes)
		if err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&after)
		bb.close()
		if got := after.TotalAlloc - before.TotalAlloc; got > limit {
			t.Fatalf("newBlackboard(%d) allocated %d bytes, want <= %d", capBytes, got, limit)
		}
	}
}

func TestBlackboardBounded(t *testing.T) {
	bb, err := newBlackboard(1024)
	if err != nil {
		t.Fatal(err)
	}
	defer bb.close()
	for i := 0; i < 200; i++ {
		bb.put(fmt.Sprintf("k%d", i), strings.Repeat("x", 100))
	}
	hits := 0
	for i := 0; i < 200; i++ {
		if _, ok := bb.get(fmt.Sprintf("k%d", i)); ok {
			hits++
		}
	}
	if hits > 1024/100+1 {
		t.Fatalf("cache exceeded cap: %d entries retained", hits)
	}
}

// ---- New ----

func TestNew(t *testing.T) {
	if _, err := New(nil, 0); err == nil {
		t.Fatal("expected nil gateway error")
	}
	for _, c := range []int64{0, -5, 4096} {
		if c <= 0 && testing.Short() {
			continue // default cap allocates ~400 MB; see report
		}
		s, err := New(&fakeGW{}, c)
		if err != nil || s == nil {
			t.Fatalf("cap %d: %v", c, err)
		}
	}
}

// ---- Plan ----

func TestPlan(t *testing.T) {
	validJSON := `{"nodes":[{"id":"a","goal":"first"},{"id":"b","goal":"second","depends_on":["a"]}]}`
	tests := []struct {
		name      string
		goal      string
		handler   func(ctx context.Context, req contracts.ChatRequest, onDelta func(string)) error
		wantErr   bool
		wantNodes int
		wantRoot  bool
	}{
		{"empty goal", "   ", nil, true, 0, false},
		{"valid", "do it", func(_ context.Context, _ contracts.ChatRequest, d func(string)) error {
			d(validJSON[:20])
			d(validJSON[20:])
			return nil
		}, false, 2, false},
		{"gateway error falls back", "do it", func(context.Context, contracts.ChatRequest, func(string)) error {
			return errors.New("boom")
		}, false, 1, true},
		{"garbage falls back", "do it", func(_ context.Context, _ contracts.ChatRequest, d func(string)) error {
			d("not json")
			return nil
		}, false, 1, true},
		{"cyclic falls back", "do it", func(_ context.Context, _ contracts.ChatRequest, d func(string)) error {
			d(`{"nodes":[{"id":"a","depends_on":["b"]},{"id":"b","depends_on":["a"]}]}`)
			return nil
		}, false, 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := &fakeGW{handler: tt.handler}
			s := newSup(t, gw)
			d, err := s.Plan(context.Background(), tt.goal)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Nodes) != tt.wantNodes {
				t.Fatalf("nodes=%d want %d", len(d.Nodes), tt.wantNodes)
			}
			if tt.wantRoot && d.Nodes[0].ID != "root" {
				t.Fatalf("expected fallback root, got %+v", d.Nodes[0])
			}
			reqs := gw.requests()
			if len(reqs) != 1 || reqs[0].Model != defaultModel ||
				!strings.Contains(reqs[0].Messages[1].Content, "GOAL:\n"+strings.TrimSpace(tt.goal)) {
				t.Fatalf("bad planner request: %+v", reqs)
			}
		})
	}
}

// ---- Run ----

func TestRunValidatesDAG(t *testing.T) {
	s := newSup(t, &fakeGW{})
	err := s.Run(context.Background(), "u", contracts.DAG{Nodes: []contracts.DAGNode{
		{ID: "a", DependsOn: []string{"b"}}, {ID: "b", DependsOn: []string{"a"}},
	}}, nil)
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err=%v", err)
	}
	if err := s.Run(context.Background(), "u", contracts.DAG{}, nil); err == nil {
		t.Fatal("expected empty dag error")
	}
}

func TestRunSingleNodeStreamsAndMeters(t *testing.T) {
	gw := &fakeGW{handler: func(_ context.Context, _ contracts.ChatRequest, d func(string)) error {
		d("hel")
		d("lo")
		return nil
	}}
	s := newSup(t, gw)
	c := &eventCollector{}
	err := s.Run(context.Background(), "user-7", contracts.DAG{Nodes: []contracts.DAGNode{{ID: "a", Goal: "say hi", Model: "custom"}}}, c.emit)
	if err != nil {
		t.Fatal(err)
	}
	reqs := gw.requests()
	if len(reqs) != 1 {
		t.Fatalf("reqs=%d", len(reqs))
	}
	r := reqs[0]
	if r.Model != "custom" || r.UserID != "user-7" || !r.Stream {
		t.Fatalf("bad request %+v", r)
	}
	if got := c.deltas("a"); got != "hello" {
		t.Fatalf("deltas=%q", got)
	}
	sts := c.statuses()
	if len(sts) != 2 || sts[0].State != stateRunning || sts[1].State != stateDone || sts[0].Goal != "say hi" {
		t.Fatalf("statuses=%+v", sts)
	}
	for _, e := range c.events {
		if e.CreatedAt.IsZero() {
			t.Fatal("event missing timestamp")
		}
	}
}

func TestRunDefaultModelAndNilEmit(t *testing.T) {
	gw := &fakeGW{}
	s := newSup(t, gw)
	if err := s.Run(context.Background(), "u", contracts.DAG{Nodes: []contracts.DAGNode{{ID: "a", Goal: "g", Model: "  "}}}, nil); err != nil {
		t.Fatal(err)
	}
	if m := gw.requests()[0].Model; m != defaultModel {
		t.Fatalf("model=%q", m)
	}
}

func TestRunDependencyOrderAndContext(t *testing.T) {
	// diamond: a -> (b, c) -> d, with d listed first to prove ordering is by deps.
	d := contracts.DAG{Nodes: []contracts.DAGNode{
		{ID: "d", Goal: "gd", DependsOn: []string{"b", "c"}},
		{ID: "b", Goal: "gb", DependsOn: []string{"a"}},
		{ID: "c", Goal: "gc", DependsOn: []string{"a"}},
		{ID: "a", Goal: "ga"},
	}}
	var mu sync.Mutex
	var order []string
	gw := &fakeGW{handler: func(_ context.Context, req contracts.ChatRequest, on func(string)) error {
		g := taskOf(req)
		mu.Lock()
		order = append(order, g)
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		on("out-" + g)
		return nil
	}}
	s := newSup(t, gw)
	c := &eventCollector{}
	if err := s.Run(context.Background(), "u", d, c.emit); err != nil {
		t.Fatal(err)
	}
	pos := map[string]int{}
	for i, g := range order {
		pos[g] = i
	}
	if len(order) != 4 || pos["ga"] != 0 || pos["gd"] != 3 {
		t.Fatalf("bad order %v", order)
	}
	for _, r := range gw.requests() {
		if taskOf(r) != "gd" {
			continue
		}
		var ctxMsg string
		for _, m := range r.Messages {
			if strings.HasPrefix(m.Content, "Context from completed upstream") {
				ctxMsg = m.Content
			}
		}
		if !strings.Contains(ctxMsg, "output of b ---\nout-gb") || !strings.Contains(ctxMsg, "output of c ---\nout-gc") {
			t.Fatalf("missing upstream context: %q", ctxMsg)
		}
		if strings.Contains(ctxMsg, "out-ga") {
			t.Fatalf("a is not a direct dependency: %q", ctxMsg)
		}
	}
	for _, id := range []string{"a", "b", "c", "d"} {
		if finalState(c, id) != stateDone {
			t.Fatalf("node %s final state %q", id, finalState(c, id))
		}
	}
}

func TestRunNoContextWithoutDeps(t *testing.T) {
	gw := &fakeGW{}
	s := newSup(t, gw)
	_ = s.Run(context.Background(), "u", contracts.DAG{Nodes: []contracts.DAGNode{{ID: "a", Goal: "g"}}}, nil)
	if n := len(gw.requests()[0].Messages); n != 2 {
		t.Fatalf("expected system+task only, got %d messages", n)
	}
}

func TestRunConcurrencyCap(t *testing.T) {
	const total = 24
	nodes := make([]contracts.DAGNode, total)
	for i := range nodes {
		nodes[i] = contracts.DAGNode{ID: fmt.Sprintf("n%d", i), Goal: "g"}
	}
	gw := &fakeGW{handler: func(ctx context.Context, _ contracts.ChatRequest, on func(string)) error {
		time.Sleep(30 * time.Millisecond)
		on("x")
		return nil
	}}
	s := newSup(t, gw)
	if err := s.Run(context.Background(), "u", contracts.DAG{Nodes: nodes}, nil); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&gw.maxSeen); got > maxConcurrency {
		t.Fatalf("max in flight %d exceeds cap %d", got, maxConcurrency)
	} else if got < 2 {
		t.Fatalf("expected parallelism, max in flight %d", got)
	}
	if len(gw.requests()) != total {
		t.Fatalf("ran %d of %d", len(gw.requests()), total)
	}
}

func TestRunConcurrencyLimitedByNodeCount(t *testing.T) {
	// 3 independent nodes must all run concurrently (limit = node count).
	var started sync.WaitGroup
	started.Add(3)
	release := make(chan struct{})
	gw := &fakeGW{handler: func(ctx context.Context, _ contracts.ChatRequest, _ func(string)) error {
		started.Done()
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}}
	s := newSup(t, gw)
	nodes := []contracts.DAGNode{{ID: "a", Goal: "g"}, {ID: "b", Goal: "g"}, {ID: "c", Goal: "g"}}
	errc := make(chan error, 1)
	go func() { errc <- s.Run(context.Background(), "u", contracts.DAG{Nodes: nodes}, nil) }()
	ok := make(chan struct{})
	go func() { started.Wait(); close(ok) }()
	select {
	case <-ok:
	case <-time.After(3 * time.Second):
		t.Fatal("nodes did not run concurrently")
	}
	close(release)
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestRunFailurePropagation(t *testing.T) {
	// a fails; b depends on a (skipped); c depends on b (skipped); x independent (done).
	d := contracts.DAG{Nodes: []contracts.DAGNode{
		{ID: "a", Goal: "fail"},
		{ID: "b", Goal: "gb", DependsOn: []string{"a"}},
		{ID: "c", Goal: "gc", DependsOn: []string{"b"}},
		{ID: "x", Goal: "ok"},
	}}
	gw := &fakeGW{handler: func(_ context.Context, req contracts.ChatRequest, on func(string)) error {
		if taskOf(req) == "fail" {
			return errors.New("upstream exploded")
		}
		on("fine")
		return nil
	}}
	s := newSup(t, gw)
	c := &eventCollector{}
	err := s.Run(context.Background(), "u", d, c.emit)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{`node "a"`, "upstream exploded", `node "b" skipped`, `node "c" skipped`} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q missing %q", msg, want)
		}
	}
	if strings.Contains(msg, `node "x"`) {
		t.Fatalf("x should not error: %q", msg)
	}
	want := map[string]string{"a": stateError, "b": stateSkipped, "c": stateSkipped, "x": stateDone}
	for id, st := range want {
		if got := finalState(c, id); got != st {
			t.Fatalf("node %s state %q want %q", id, got, st)
		}
	}
	for _, r := range gw.requests() {
		if g := taskOf(r); g == "gb" || g == "gc" {
			t.Fatalf("skipped node %q reached gateway", g)
		}
	}
}

func TestRunContextCancel(t *testing.T) {
	d := contracts.DAG{Nodes: []contracts.DAGNode{
		{ID: "a", Goal: "slow"},
		{ID: "b", Goal: "gb", DependsOn: []string{"a"}},
	}}
	started := make(chan struct{})
	gw := &fakeGW{handler: func(ctx context.Context, _ contracts.ChatRequest, _ func(string)) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	s := newSup(t, gw)
	ctx, cancel := context.WithCancel(context.Background())
	c := &eventCollector{}
	errc := make(chan error, 1)
	go func() { errc <- s.Run(ctx, "u", d, c.emit) }()
	<-started
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if finalState(c, "a") != stateError {
		t.Fatalf("a state %q", finalState(c, "a"))
	}
	// b either sees a's closed done channel (dep failed) or ctx.Done; both skip.
	if st := finalState(c, "b"); st != stateSkipped {
		t.Fatalf("b state %q", st)
	}
}

func TestRunPreCancelled(t *testing.T) {
	gw := &fakeGW{}
	s := newSup(t, gw)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx, "u", contracts.DAG{Nodes: []contracts.DAGNode{
			{ID: "a", Goal: "g"}, {ID: "b", Goal: "g", DependsOn: []string{"a"}},
		}}, nil)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock on pre-cancelled ctx")
	}
}

func TestDependencyContextHelper(t *testing.T) {
	bb, _ := newBlackboard(testCap)
	defer bb.close()
	bb.put("a", "AAA")
	tests := []struct {
		name string
		n    contracts.DAGNode
		want string // substring; "" means expect empty result
	}{
		{"no deps", contracts.DAGNode{ID: "x"}, ""},
		{"evicted/missing deps", contracts.DAGNode{ID: "x", DependsOn: []string{"zz"}}, ""},
		{"present", contracts.DAGNode{ID: "x", DependsOn: []string{"a", "zz"}}, "output of a ---\nAAA"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := dependencyContext(tt.n, bb)
			if tt.want == "" {
				if got != "" {
					t.Fatalf("want empty, got %q", got)
				}
				return
			}
			if !strings.Contains(got, tt.want) || strings.Contains(got, "zz") {
				t.Fatalf("got %q", got)
			}
		})
	}
}

func TestEmitter(t *testing.T) {
	var got []contracts.SyncEvent
	em := newEmitter(func(e contracts.SyncEvent) { got = append(got, e) })
	em.delta("n", "")
	if len(got) != 0 {
		t.Fatal("empty delta should be dropped")
	}
	em.delta("n", "hi")
	em.status("n", "goal", stateError, "bad")
	if len(got) != 2 || got[0].Kind != "subagent_delta" || got[1].Kind != "status" {
		t.Fatalf("%+v", got)
	}
	var sp statusPayload
	if err := json.Unmarshal(got[1].Payload, &sp); err != nil || sp.Err != "bad" || sp.State != stateError || sp.Goal != "goal" {
		t.Fatalf("%+v %v", sp, err)
	}
	newEmitter(nil).delta("n", "x") // must not panic
}

func TestRunIsRaceFreeUnderLoad(t *testing.T) {
	// wide fan-out then fan-in, several concurrent Runs on one supervisor.
	nodes := []contracts.DAGNode{}
	deps := []string{}
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("m%d", i)
		nodes = append(nodes, contracts.DAGNode{ID: id, Goal: id})
		deps = append(deps, id)
	}
	nodes = append(nodes, contracts.DAGNode{ID: "sink", Goal: "sink", DependsOn: deps})
	gw := &fakeGW{handler: func(_ context.Context, req contracts.ChatRequest, on func(string)) error {
		on(taskOf(req))
		return nil
	}}
	s := newSup(t, gw)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := &eventCollector{}
			if err := s.Run(context.Background(), "u", contracts.DAG{Nodes: nodes}, c.emit); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

// testCap keeps blackboards small: ristretto preallocates ~50x MaxCost bytes,
// so the production default (8 MiB) costs ~400 MB per instance (see report).
const testCap = 1 << 16

func newSup(t *testing.T, gw contracts.Gateway) contracts.Supervisor {
	t.Helper()
	s, err := New(gw, testCap)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
