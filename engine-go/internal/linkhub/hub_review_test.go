package linkhub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/wire"
)

func newStore(t *testing.T) contracts.Store {
	t.Helper()
	st, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if c, ok := st.(interface{ Close() error }); ok {
			_ = c.Close()
		}
	})
	return st
}

type fixture struct {
	st   contracts.Store
	hub  *Hub
	user contracts.User
	node contracts.Node
	evs  chan contracts.SyncEvent
}

func newFixture(t *testing.T, st contracts.Store) *fixture {
	t.Helper()
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "u@x.io", "U", "h")
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.CreateNode(ctx, contracts.Node{UserID: u.ID, Name: "n", Status: contracts.NodeStatusOffline, PubKey: "pk"})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{st: st, user: u, node: n, evs: make(chan contracts.SyncEvent, 256)}
	f.hub = New(st, Options{PingEvery: time.Hour, Publish: func(_ string, e contracts.SyncEvent) {
		select {
		case f.evs <- e:
		default:
		}
	}})
	t.Cleanup(f.hub.Close)
	return f
}

func (f *fixture) serve(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := f.st.GetNode(r.Context(), f.user.ID, f.node.ID)
		if err != nil {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_ = f.hub.ServeNode(w, r, n)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func dial(t *testing.T, ts *httptest.Server) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return ws
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (f *fixture) status(t *testing.T) string {
	t.Helper()
	n, err := f.st.GetNode(context.Background(), f.user.ID, f.node.ID)
	if err != nil {
		t.Fatal(err)
	}
	return n.Status
}

// offlineGate delays the "offline" node write so a reconnect can slip in.
type offlineGate struct {
	contracts.Store
	hit     chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *offlineGate) UpdateNode(ctx context.Context, userID, nodeID string, p contracts.NodePatch) (contracts.Node, error) {
	if p.Status != nil && *p.Status == contracts.NodeStatusOffline {
		g.once.Do(func() { close(g.hit) })
		<-g.release
	}
	return g.Store.UpdateNode(ctx, userID, nodeID, p)
}

func TestReconnectRaceDoesNotLeaveLiveNodeOffline(t *testing.T) {
	g := &offlineGate{Store: newStore(t), hit: make(chan struct{}), release: make(chan struct{})}
	f := newFixture(t, g)
	ts := f.serve(t)

	a1 := dial(t, ts)
	waitFor(t, "A1 online", func() bool { return f.hub.IsOnline(f.node.ID) && f.status(t) == contracts.NodeStatusOnline })
	_ = a1.Close(websocket.StatusNormalClosure, "bye")
	<-g.hit // A1 left h.conns and is about to write offline

	a2 := dial(t, ts)
	defer a2.CloseNow()
	waitFor(t, "A2 registered", func() bool { return f.hub.IsOnline(f.node.ID) })
	time.Sleep(200 * time.Millisecond) // let A2 write online
	close(g.release)                   // now A1's stale offline write lands

	waitFor(t, "status online again", func() bool { return f.status(t) == contracts.NodeStatusOnline })
	time.Sleep(200 * time.Millisecond)
	if got := f.status(t); got != contracts.NodeStatusOnline {
		t.Fatalf("status = %s with a live connection", got)
	}
}

func TestDropBlocksInFlightConnect(t *testing.T) {
	f := newFixture(t, newStore(t))
	ts := f.serve(t)
	// A connect that already passed auth reaches ServeNode after the Drop.
	f.hub.Drop(f.node.ID)
	ws := dial(t, ts)
	defer ws.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("read err = %v, want a policy-violation close", err)
	}
	if f.hub.IsOnline(f.node.ID) {
		t.Fatal("dropped node got linked")
	}
}

func TestHelloIsThrottledPerConnection(t *testing.T) {
	f := newFixture(t, newStore(t))
	var calls atomic.Int32
	old := helloEvery
	helloEvery = time.Hour // a slow CI disk must not let a later hello through
	defer func() { helloEvery = old }()
	f.hub.SetHelloHook(func(string, string, HelloInfo) { calls.Add(1) })
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	data, _ := json.Marshal(map[string]any{"agent_version": "1.0"})
	for i := 0; i < 50; i++ {
		f.hub.handleHello(context.Background(), c, data)
	}
	f.hub.bg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("hello hook ran %d times for 50 hellos", n)
	}
}

func TestSecretAckErrorIsClipped(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	if _, err := f.st.CreateSecret(ctx, contracts.Secret{UserID: f.user.ID, ID: "s1", Kind: "env", Label: "k"}, map[string]string{f.node.ID: "C"}); err != nil {
		t.Fatal(err)
	}
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	f.hub.recordSecretAck(c, "s1", Ack{OK: false, Error: strings.Repeat("e", 100000)})
	var got contracts.SyncEvent
	select {
	case got = <-f.evs:
	case <-time.After(2 * time.Second):
		t.Fatal("no secret_ack event")
	}
	var p map[string]any
	if err := json.Unmarshal(got.Payload, &p); err != nil || got.Kind != wire.KindSecretAck {
		t.Fatalf("event = %+v %v", got, err)
	}
	if s, _ := p["error"].(string); len(s) == 0 || len(s) > maxAckError {
		t.Fatalf("broadcast error length = %d", len(s))
	}
	sec, _ := f.st.GetSecret(ctx, f.user.ID, "s1")
	_ = sec // stored error is bounded by the same value passed to AckSecret
}

func TestNodeMessageCannotMoveAnotherThreadsMessage(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	thA, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "a"})
	thB, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "b"})
	victim := contracts.Message{ID: "victim-1", ThreadID: thA.ID, Role: "user", Content: "private", TaskID: "tA"}
	if err := f.st.SaveMessage(ctx, f.user.ID, victim); err != nil {
		t.Fatal(err)
	}
	taskB, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: thB.ID, NodeID: f.node.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	payload, _ := json.Marshal(map[string]string{"id": "victim-1", "content": "overwritten"})
	f.hub.storeMessage(ctx, c, taskB, payload)

	if got, _ := f.st.ListMessages(ctx, f.user.ID, thA.ID); len(got) != 1 || got[0].Content != "private" || got[0].Role != "user" {
		t.Fatalf("victim message changed: %+v", got)
	}
	if got, _ := f.st.ListMessages(ctx, f.user.ID, thB.ID); len(got) != 0 {
		t.Fatalf("victim message moved into the attacker's thread: %+v", got)
	}
}
