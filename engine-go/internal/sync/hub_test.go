package sync

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

// fakeStore implements only EventsSince; other Store methods panic via the nil
// embedded interface, which would flag unexpected use.
type fakeStore struct {
	contracts.EventStore
	mu     stdsync.Mutex
	events map[string][]contracts.SyncEvent
	err    error
	// onQuery runs inside EventsSince, before results are returned, to
	// simulate publishes racing with the replay.
	onQuery func()
}

func (f *fakeStore) EventsSince(_ context.Context, userID string, since int64) ([]contracts.SyncEvent, error) {
	if f.onQuery != nil {
		f.onQuery()
	}
	if f.err != nil {
		return nil, f.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.SyncEvent
	for _, e := range f.events[userID] {
		if e.SeqID > since {
			out = append(out, e)
		}
	}
	return out, nil
}

func ev(seq int64, kind string) contracts.SyncEvent {
	return contracts.SyncEvent{
		SeqID: seq, ThreadID: "t1", Kind: kind,
		Payload:   []byte(`{"n":` + strconv.FormatInt(seq, 10) + `}`),
		CreatedAt: time.Unix(1700000000+seq, 0).UTC(),
	}
}

func (h *Hub) count(userID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs[userID])
}

func (h *Hub) users() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---- Hub unit tests ----

func TestHubAddRemovePrunes(t *testing.T) {
	h := New()
	a := &client{userID: "u", send: make(chan contracts.SyncEvent, 1), cancel: func() {}}
	b := &client{userID: "u", send: make(chan contracts.SyncEvent, 1), cancel: func() {}}
	h.add(a)
	h.add(b)
	if h.count("u") != 2 {
		t.Fatalf("want 2 subs, got %d", h.count("u"))
	}
	h.remove(a)
	if h.count("u") != 1 || h.users() != 1 {
		t.Fatalf("after remove a: count=%d users=%d", h.count("u"), h.users())
	}
	h.remove(a) // idempotent
	h.remove(b)
	if h.users() != 0 {
		t.Fatalf("empty user set must be pruned, users=%d", h.users())
	}
	h.remove(b) // remove from unknown user: no panic
}

func TestHubPublishTable(t *testing.T) {
	tests := []struct {
		name      string
		subs      map[string]int // userID -> client count
		publishTo string
		wantGot   map[string]int
	}{
		{"no subscribers", nil, "u1", nil},
		{"single", map[string]int{"u1": 1}, "u1", map[string]int{"u1": 1}},
		{"fanout to all of one user", map[string]int{"u1": 3}, "u1", map[string]int{"u1": 3}},
		{"other users isolated", map[string]int{"u1": 2, "u2": 2}, "u1", map[string]int{"u1": 2, "u2": 0}},
		{"unknown user", map[string]int{"u1": 1}, "zz", map[string]int{"u1": 0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := New()
			clients := map[string][]*client{}
			for u, n := range tc.subs {
				for i := 0; i < n; i++ {
					c := &client{userID: u, send: make(chan contracts.SyncEvent, 4), cancel: func() {}}
					h.add(c)
					clients[u] = append(clients[u], c)
				}
			}
			h.Publish(tc.publishTo, ev(1, "message"))
			for u, want := range tc.wantGot {
				got := 0
				for _, c := range clients[u] {
					got += len(c.send)
				}
				if got != want {
					t.Errorf("user %s: got %d deliveries, want %d", u, got, want)
				}
			}
		})
	}
}

func TestHubPublishDropsSlowClientWithoutBlocking(t *testing.T) {
	h := New()
	var dropped int
	var mu stdsync.Mutex
	slow := &client{userID: "u", send: make(chan contracts.SyncEvent, 1), cancel: func() { mu.Lock(); dropped++; mu.Unlock() }}
	fast := &client{userID: "u", send: make(chan contracts.SyncEvent, 10), cancel: func() {}}
	h.add(slow)
	h.add(fast)

	done := make(chan struct{})
	go func() {
		for i := int64(1); i <= 5; i++ {
			h.Publish("u", ev(i, "message")) // slow fills at 2nd publish
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a slow consumer")
	}
	mu.Lock()
	defer mu.Unlock()
	// drop uses sync.Once so cancel runs exactly once despite repeated overflow.
	if dropped != 1 {
		t.Fatalf("slow client cancel called %d times, want 1", dropped)
	}
	if len(fast.send) != 5 {
		t.Fatalf("fast client got %d events, want 5", len(fast.send))
	}
}

func TestClientDropIdempotentConcurrent(t *testing.T) {
	var n int
	var mu stdsync.Mutex
	c := &client{cancel: func() { mu.Lock(); n++; mu.Unlock() }}
	var wg stdsync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.drop() }()
	}
	wg.Wait()
	if n != 1 {
		t.Fatalf("cancel ran %d times, want 1", n)
	}
}

func TestHubConcurrentPublishAddRemove(t *testing.T) {
	h := New()
	var wg stdsync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				c := &client{userID: "u", send: make(chan contracts.SyncEvent, 2), cancel: func() {}}
				h.add(c)
				h.remove(c)
			}
		}()
		go func() {
			defer wg.Done()
			for j := int64(0); j < 200; j++ {
				h.Publish("u", ev(j, "status"))
			}
		}()
	}
	wg.Wait()
	if h.users() != 0 {
		t.Fatalf("leaked subscriptions: %d", h.users())
	}
}

// ---- ServeWS integration (real websocket client over httptest) ----

func newServer(t *testing.T, h *Hub, store contracts.EventStore, user string, serveErr chan<- error) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := h.ServeWS(w, r, user, store)
		if serveErr != nil {
			serveErr <- err
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func dial(t *testing.T, srv *httptest.Server) (*websocket.Conn, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn, ctx
}

func readEv(t *testing.T, ctx context.Context, conn *websocket.Conn) wireEvent {
	t.Helper()
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		var w wireEvent
		var raw map[string]json.RawMessage
		if err := wsjson.Read(rctx, conn, &raw); err != nil {
			t.Fatalf("read event: %v", err)
		}
		if _, isHead := raw["head_seq_id"]; isHead {
			continue // handshake frame; see TestServeWSSendsHeadSeqBeforeReplay
		}
		b, _ := json.Marshal(raw)
		if err := json.Unmarshal(b, &w); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		return w
	}
}

// drainAsync keeps reading so the server's close handshake completes promptly
// (nhooyr's Close waits for the peer's close frame).
func drainAsync(ctx context.Context, conn *websocket.Conn) {
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
}

func expectNoEvent(t *testing.T, ctx context.Context, conn *websocket.Conn, d time.Duration) {
	t.Helper()
	rctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for {
		var raw map[string]json.RawMessage
		if err := wsjson.Read(rctx, conn, &raw); err != nil {
			return
		}
		if _, isHead := raw["head_seq_id"]; isHead {
			continue
		}
		t.Fatalf("unexpected frame %v", raw)
	}
}

func TestServeWSReplayThenLive(t *testing.T) {
	tests := []struct {
		name      string
		lastSeq   int64
		stored    []int64
		wantReply []int64
	}{
		{"fresh client gets everything", 0, []int64{1, 2, 3}, []int64{1, 2, 3}},
		{"partial replay", 2, []int64{1, 2, 3, 4}, []int64{3, 4}},
		{"fully caught up", 4, []int64{1, 2, 3, 4}, nil},
		{"empty vault", 0, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := &fakeStore{events: map[string][]contracts.SyncEvent{}}
			for _, s := range tc.stored {
				st.events["u1"] = append(st.events["u1"], ev(s, "message"))
			}
			h := New()
			srv := newServer(t, h, st, "u1", nil)
			conn, ctx := dial(t, srv)
			if err := wsjson.Write(ctx, conn, hello{LastSeqID: tc.lastSeq}); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.wantReply {
				got := readEv(t, ctx, conn)
				if got.SeqID != want {
					t.Fatalf("replay seq=%d want %d", got.SeqID, want)
				}
				wantPayload := `{"n":` + strconv.FormatInt(want, 10) + `}`
				if got.ThreadID != "t1" || got.Kind != "message" || string(got.Payload) != wantPayload {
					t.Fatalf("bad wire event: %+v payload=%s", got, got.Payload)
				}
				if !got.CreatedAt.Equal(time.Unix(1700000000+want, 0)) {
					t.Fatalf("created_at %v", got.CreatedAt)
				}
			}
			waitFor(t, "client registration", func() bool { return h.count("u1") == 1 })

			// Live: higher seq is delivered, other users' are not.
			h.Publish("other", ev(99, "message"))
			h.Publish("u1", ev(100, "status"))
			got := readEv(t, ctx, conn)
			if got.SeqID != 100 || got.Kind != "status" {
				t.Fatalf("live event = %+v", got)
			}
		})
	}
}

func TestServeWSLiveDedupAndMonotonic(t *testing.T) {
	st := &fakeStore{events: map[string][]contracts.SyncEvent{"u1": {ev(1, "message"), ev(2, "message")}}}
	h := New()
	// Publish during the replay query: seq 2 overlaps replay (must be skipped),
	// 3 is new, 3 again and 1 are stale duplicates.
	st.onQuery = func() {
		h.Publish("u1", ev(2, "message"))
		h.Publish("u1", ev(3, "message"))
		h.Publish("u1", ev(3, "message"))
		h.Publish("u1", ev(1, "message"))
	}
	srv := newServer(t, h, st, "u1", nil)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{LastSeqID: 0})
	var seqs []int64
	for i := 0; i < 3; i++ {
		seqs = append(seqs, readEv(t, ctx, conn).SeqID)
	}
	if seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Fatalf("sequence = %v, want [1 2 3]", seqs)
	}
	expectNoEvent(t, ctx, conn, 200*time.Millisecond)
}

func TestServeWSEmptyPayloadIsNull(t *testing.T) {
	st := &fakeStore{events: map[string][]contracts.SyncEvent{"u1": {{SeqID: 1, Kind: "status"}}}}
	h := New()
	srv := newServer(t, h, st, "u1", nil)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{})
	got := readEv(t, ctx, conn)
	if string(got.Payload) != "null" {
		t.Fatalf("payload = %s, want null", got.Payload)
	}
}

func TestWireEventShape(t *testing.T) {
	b, err := json.Marshal(wireEvent{SeqID: 5, ThreadID: "t", Kind: "message", Payload: json.RawMessage(`{"a":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"seq_id", "thread_id", "kind", "payload", "created_at"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing json key %q in %s", k, b)
		}
	}
}

func TestServeWSUserIsolation(t *testing.T) {
	st := &fakeStore{events: map[string][]contracts.SyncEvent{
		"u1": {ev(1, "message")},
		"u2": {ev(7, "message")},
	}}
	h := New()
	srv := newServer(t, h, st, "u1", nil)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{})
	if got := readEv(t, ctx, conn); got.SeqID != 1 {
		t.Fatalf("got seq %d, replay leaked another user's data", got.SeqID)
	}
	h.Publish("u2", ev(8, "message"))
	expectNoEvent(t, ctx, conn, 150*time.Millisecond)
}

func TestServeWSMultipleClientsSameUser(t *testing.T) {
	st := &fakeStore{events: map[string][]contracts.SyncEvent{}}
	h := New()
	srv := newServer(t, h, st, "u1", nil)
	const n = 4
	conns := make([]*websocket.Conn, n)
	var ctx context.Context
	for i := range conns {
		conns[i], ctx = dial(t, srv)
		_ = wsjson.Write(ctx, conns[i], hello{})
	}
	waitFor(t, "all registered", func() bool { return h.count("u1") == n })
	for s := int64(1); s <= 20; s++ {
		h.Publish("u1", ev(s, "message"))
	}
	for i, c := range conns {
		for s := int64(1); s <= 20; s++ {
			if got := readEv(t, ctx, c); got.SeqID != s {
				t.Fatalf("client %d: got %d want %d", i, got.SeqID, s)
			}
		}
	}
}

func TestServeWSStoreErrorReturned(t *testing.T) {
	boom := errors.New("vault locked")
	st := &fakeStore{err: boom}
	h := New()
	serveErr := make(chan error, 1)
	srv := newServer(t, h, st, "u1", serveErr)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{})
	drainAsync(ctx, conn)
	select {
	case err := <-serveErr:
		if !errors.Is(err, boom) {
			t.Fatalf("ServeWS err = %v, want %v", err, boom)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeWS did not return")
	}
	waitFor(t, "deregistration", func() bool { return h.users() == 0 })
}

func TestServeWSBadHandshake(t *testing.T) {
	tests := []struct {
		name string
		send func(ctx context.Context, c *websocket.Conn) error
	}{
		{"not json", func(ctx context.Context, c *websocket.Conn) error {
			return c.Write(ctx, websocket.MessageText, []byte("hello there"))
		}},
		{"wrong type", func(ctx context.Context, c *websocket.Conn) error {
			return c.Write(ctx, websocket.MessageText, []byte(`{"last_seq_id":"abc"}`))
		}},
		{"client closes before hello", func(ctx context.Context, c *websocket.Conn) error {
			return c.Close(websocket.StatusNormalClosure, "")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := New()
			serveErr := make(chan error, 1)
			srv := newServer(t, h, &fakeStore{}, "u1", serveErr)
			conn, ctx := dial(t, srv)
			drainAsync(ctx, conn)
			_ = tc.send(ctx, conn)
			select {
			case err := <-serveErr:
				if err == nil {
					t.Fatal("expected error from bad handshake")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("ServeWS did not return")
			}
			if h.users() != 0 {
				t.Fatalf("client registered despite bad handshake")
			}
		})
	}
}

func TestServeWSNonWebSocketRequest(t *testing.T) {
	h := New()
	serveErr := make(chan error, 1)
	srv := newServer(t, h, &fakeStore{}, "u1", serveErr)
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if err := <-serveErr; err == nil {
		t.Fatal("expected upgrade error")
	}
	if resp.StatusCode < 400 {
		t.Fatalf("status %d, want 4xx", resp.StatusCode)
	}
}

func TestServeWSClientDisconnectDeregisters(t *testing.T) {
	h := New()
	serveErr := make(chan error, 1)
	srv := newServer(t, h, &fakeStore{}, "u1", serveErr)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{})
	waitFor(t, "registered", func() bool { return h.count("u1") == 1 })
	_ = conn.Close(websocket.StatusNormalClosure, "bye")
	select {
	case <-serveErr:
	case <-time.After(5 * time.Second):
		t.Fatal("ServeWS did not exit after client close")
	}
	waitFor(t, "deregistered", func() bool { return h.users() == 0 })
}

func TestServeWSSlowClientIsDropped(t *testing.T) {
	h := New()
	serveErr := make(chan error, 1)
	// Block replay so the send buffer overflows while the connection is
	// registered but not yet draining.
	release := make(chan struct{})
	st := &fakeStore{}
	st.onQuery = func() { <-release }
	srv := newServer(t, h, st, "u1", serveErr)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{})
	drainAsync(ctx, conn)
	waitFor(t, "registered", func() bool { return h.count("u1") == 1 })
	for i := int64(1); i <= sendBuffer+5; i++ {
		h.Publish("u1", ev(i, "message")) // never blocks
	}
	close(release)
	select {
	case <-serveErr:
	case <-time.After(5 * time.Second):
		t.Fatal("slow client was not dropped")
	}
	waitFor(t, "deregistered", func() bool { return h.users() == 0 })
	_ = ctx
	_ = conn
}

func TestServeWSConcurrentPublishersOrdered(t *testing.T) {
	h := New()
	srv := newServer(t, h, &fakeStore{}, "u1", nil)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{})
	waitFor(t, "registered", func() bool { return h.count("u1") == 1 })
	const total = 100
	go func() {
		for s := int64(1); s <= total; s++ {
			h.Publish("u1", ev(s, "subagent_delta"))
		}
	}()
	var last int64
	for i := 0; i < total; i++ {
		got := readEv(t, ctx, conn)
		if got.SeqID <= last {
			t.Fatalf("non-monotonic: %d after %d", got.SeqID, last)
		}
		last = got.SeqID
	}
}

// headStore adds the cheap HeadSeq path to fakeStore.
type headStore struct {
	*fakeStore
	head int64
}

func (s *headStore) HeadSeq(context.Context, string) (int64, error) { return s.head, nil }

func TestServeWSSendsHeadSeqBeforeReplay(t *testing.T) {
	fs := &fakeStore{events: map[string][]contracts.SyncEvent{"u1": {ev(1, "message"), ev(2, "message"), ev(3, "message")}}}
	cases := []struct {
		name  string
		store contracts.EventStore
		user  string
		want  int64
	}{
		{"fallback scan", fs, "u1", 3},
		{"HeadSeq store", &headStore{fakeStore: fs, head: 7}, "u1", 7},
		{"empty log", fs, "nobody", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t, New(), tc.store, tc.user, nil)
			conn, ctx := dial(t, srv)
			if err := wsjson.Write(ctx, conn, hello{LastSeqID: 1}); err != nil {
				t.Fatal(err)
			}
			var raw map[string]json.RawMessage
			if err := wsjson.Read(ctx, conn, &raw); err != nil {
				t.Fatal(err)
			}
			if _, isEvent := raw["kind"]; isEvent || len(raw) != 1 {
				t.Fatalf("first frame must be the head frame only, got %v", raw)
			}
			var head int64
			if err := json.Unmarshal(raw["head_seq_id"], &head); err != nil || head != tc.want {
				t.Fatalf("head_seq_id = %s, want %d (%v)", raw["head_seq_id"], tc.want, err)
			}
			if tc.user == "u1" { // replay follows the head frame
				if got := readEv(t, ctx, conn); got.SeqID != 2 {
					t.Fatalf("first replayed seq = %d", got.SeqID)
				}
			}
		})
	}
}

// A seq_id 0 event (live step output) is ephemeral: it always passes the replay high-water mark
// and never moves it, so the next stored event still arrives.
func TestServeWSEphemeralSeqZeroPassesThrough(t *testing.T) {
	st := &fakeStore{events: map[string][]contracts.SyncEvent{"u1": {ev(5, "message")}}}
	h := New()
	srv := newServer(t, h, st, "u1", nil)
	conn, ctx := dial(t, srv)
	_ = wsjson.Write(ctx, conn, hello{LastSeqID: 0})
	if got := readEv(t, ctx, conn); got.SeqID != 5 {
		t.Fatalf("replay = %+v", got)
	}
	waitFor(t, "client registration", func() bool { return h.count("u1") == 1 })
	h.Publish("u1", ev(0, "step_output"))
	h.Publish("u1", ev(0, "step_output"))
	h.Publish("u1", ev(6, "message"))
	for i, want := range []struct {
		seq  int64
		kind string
	}{{0, "step_output"}, {0, "step_output"}, {6, "message"}} {
		got := readEv(t, ctx, conn)
		if got.SeqID != want.seq || got.Kind != want.kind {
			t.Fatalf("event %d = %+v, want %+v", i, got, want)
		}
	}
}
