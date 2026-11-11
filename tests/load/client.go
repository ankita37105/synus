package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

const cookieName = "synus_session"

// Harness holds shared state for every virtual client.
type Harness struct {
	hub      *Hub
	http     *http.Client
	wsHTTP   *http.Client
	rec      *Recorder
	ipSeq    atomic.Uint32
	compress bool

	chatMu sync.Mutex
	chat   map[string]*chatTrack // task id -> timing for end-to-end chat latency
}

type chatTrack struct {
	first time.Time
	done  time.Time
}

func NewHarness(h *Hub, rec *Recorder, compress bool) *Harness {
	tr := &http.Transport{
		MaxIdleConns: 2000, MaxIdleConnsPerHost: 2000, MaxConnsPerHost: 0,
		IdleConnTimeout: 60 * time.Second, DisableCompression: true,
	}
	return &Harness{hub: h, rec: rec, compress: compress, chat: map[string]*chatTrack{},
		http:   &http.Client{Transport: tr, Timeout: 60 * time.Second},
		wsHTTP: &http.Client{Transport: tr}}
}

// nextIP returns a unique private address used as X-Forwarded-For.
func (h *Harness) nextIP() string {
	i := h.ipSeq.Add(1)
	return fmt.Sprintf("10.%d.%d.%d", (i>>16)&255, (i>>8)&255, i&255)
}

// VU is one virtual user (cookie-authenticated, like the web app).
type VU struct {
	Idx    int
	Email  string
	Pass   string
	ID     string
	Cookie string
	IP     string

	NodeID   string
	Node     *FakeNode
	Threads  []string
	ThreadMu sync.Mutex
	ChatBusy atomic.Bool
	Head     int64 // last seq id known after seeding
	NEvents  int
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Do performs an API call, records latency under op and returns the status.
func (h *Harness) Do(u *VU, op, method, path string, in, out any) (int, error) {
	return h.DoIP(u, u.IP, op, method, path, in, out)
}

func (h *Harness) DoIP(u *VU, ip, op, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.hub.Base+path, body)
	if err != nil {
		return 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if u != nil && u.Cookie != "" {
		req.Header.Set("Cookie", cookieName+"="+u.Cookie)
	}
	if method != "GET" {
		req.Header.Set("X-Synus-CSRF", "1")
	}
	req.Header.Set("X-Forwarded-For", ip)
	t0 := time.Now()
	resp, err := h.http.Do(req)
	if err != nil {
		h.add(op, time.Since(t0), "transport: "+shortErr(err))
		return 0, err
	}
	data, rerr := io.ReadAll(resp.Body)
	resp.Body.Close()
	d := time.Since(t0)
	if rerr != nil {
		h.add(op, d, "read body: "+shortErr(rerr))
		return resp.StatusCode, rerr
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		kind := fmt.Sprintf("%d %s", resp.StatusCode, e.Error.Code)
		h.add(op, d, kind)
		return resp.StatusCode, fmt.Errorf("%s %s: %s", method, path, kind)
	}
	h.add(op, d, "")
	if u != nil && (path == "/api/login" || path == "/api/register") {
		for _, c := range resp.Cookies() {
			if c.Name == cookieName {
				u.Cookie = c.Value
			}
		}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && len(s)-i < 80 {
		s = s[i+2:]
	}
	if len(s) > 70 {
		s = s[:70]
	}
	return s
}

type authResp struct {
	Token string `json:"token"`
	User  struct {
		ID string `json:"id"`
	} `json:"user"`
}

func (h *Harness) Register(u *VU, op string) error {
	var r authResp
	_, err := h.Do(u, op, "POST", "/api/register", map[string]string{"email": u.Email, "password": u.Pass, "name": fmt.Sprintf("load user %d", u.Idx)}, &r)
	if err != nil {
		return err
	}
	u.ID = r.User.ID
	if u.Cookie == "" {
		return fmt.Errorf("register: no session cookie")
	}
	return nil
}

func (h *Harness) Login(u *VU, op string) error {
	var r authResp
	_, err := h.Do(u, op, "POST", "/api/login", map[string]string{"email": u.Email, "password": u.Pass}, &r)
	return err
}

// ---------- fake node (synus-link look-alike) ----------

type Frame struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

func uuid() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	s := hex.EncodeToString(b)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

func pubFingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:20])
	var parts []string
	for i := 0; i < len(s); i += 4 {
		parts = append(parts, s[i:i+4])
	}
	return strings.Join(parts, "-")
}

type FakeNode struct {
	h       *Harness
	NodeID  string
	Token   string
	conn    *websocket.Conn
	cancel  context.CancelFunc
	dropped atomic.Bool

	RunDeltas int // deltas per run
	Runs      atomic.Int64
	Frames    atomic.Int64
	WriteErrs atomic.Int64
}

// NodeRec is an enrolled (registered) node that can be connected repeatedly.
type NodeRec struct {
	Owner  *VU
	NodeID string
	Token  string
}

// EnrollNode does the installer half: join-token (owner session) -> register.
func (h *Harness) EnrollNode(owner *VU, name, prefix string) (*NodeRec, error) {
	var jt struct {
		Node struct {
			ID string `json:"id"`
		} `json:"node"`
		JoinToken string `json:"join_token"`
	}
	// unique IP per call: join-token is limited per user AND per IP
	if _, err := h.DoIP(owner, h.nextIP(), prefix+"POST /api/nodes/join-token", "POST", "/api/nodes/join-token", map[string]string{"name": name}, &jt); err != nil {
		return nil, err
	}
	pub := make([]byte, 32)
	_, _ = rand.Read(pub)
	var reg struct {
		NodeID    string `json:"node_id"`
		NodeToken string `json:"node_token"`
	}
	if _, err := h.DoIP(nil, h.nextIP(), prefix+"POST /api/node/register", "POST", "/api/node/register", map[string]string{
		"join_token": jt.JoinToken, "pubkey": base64.StdEncoding.EncodeToString(pub),
		"pubkey_fingerprint": pubFingerprint(pub), "agent_version": "0.0.0-load", "hostname": "load-" + name,
	}, &reg); err != nil {
		return nil, err
	}
	return &NodeRec{Owner: owner, NodeID: reg.NodeID, Token: reg.NodeToken}, nil
}

// StartNode = EnrollNode + ConnectNode (what a fresh install does).
func (h *Harness) StartNode(ctx context.Context, owner *VU, name, prefix string, hb time.Duration, deltas int) (*FakeNode, error) {
	rec, err := h.EnrollNode(owner, name, prefix)
	if err != nil {
		return nil, err
	}
	return h.ConnectNode(ctx, rec, prefix, hb, deltas)
}

// ConnectNode opens the link websocket and sends hello (+ schedules), like synus-link does on boot.
func (h *Harness) ConnectNode(ctx context.Context, rec *NodeRec, prefix string, hb time.Duration, deltas int) (*FakeNode, error) {
	n := &FakeNode{h: h, NodeID: rec.NodeID, Token: rec.Token, RunDeltas: deltas}
	nctx, cancel := context.WithCancel(context.Background())
	n.cancel = cancel
	t0 := time.Now()
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+rec.Token)
	hdr.Set("X-Forwarded-For", h.nextIP())
	conn, _, err := websocket.Dial(ctx, h.hub.WSBase+"/api/node/link", &websocket.DialOptions{HTTPHeader: hdr, HTTPClient: h.wsHTTP})
	if err != nil {
		h.rec.Add(prefix+"WS /api/node/link connect", time.Since(t0), "dial: "+shortErr(err))
		cancel()
		return nil, err
	}
	h.rec.Add(prefix+"WS /api/node/link connect", time.Since(t0), "")
	conn.SetReadLimit(8 << 20)
	n.conn = conn
	n.send("hello", map[string]any{"node_id": n.NodeID, "agent_version": "0.0.0-load", "link_version": "0.0.0-load", "arch": "amd64", "resources": n.resources()})
	n.send("schedules", map[string]any{"schedules": []any{}})
	go n.readLoop(nctx)
	go n.heartbeat(nctx, hb)
	return n, nil
}

func (n *FakeNode) resources() map[string]any {
	return map[string]any{"cpu_pct": 5.5, "mem_used_mb": 900, "mem_total_mb": 4096, "disk_used_gb": 12.5, "disk_total_gb": 80.0}
}

func (n *FakeNode) send(typ string, data any) {
	raw, _ := json.Marshal(data)
	b, _ := json.Marshal(Frame{ID: uuid(), Type: typ, Data: raw})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := n.conn.Write(ctx, websocket.MessageText, b); err != nil {
		n.WriteErrs.Add(1)
	}
}

func (n *FakeNode) ack(ref string, ok bool, errMsg string) {
	m := map[string]any{"ref_id": ref, "ok": ok}
	if errMsg != "" {
		m["error"] = errMsg
	}
	n.send("ack", m)
}

func (n *FakeNode) heartbeat(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	// jitter the phase so 500 nodes do not beat in lock-step
	var j [1]byte
	_, _ = rand.Read(j[:])
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Duration(j[0]) * every / 256):
	}
	t := time.NewTicker(every)
	defer t.Stop()
	i := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			i++
			if i%3 == 0 { // a re-hello now and then (reconnect-like traffic)
				n.send("hello", map[string]any{"node_id": n.NodeID, "agent_version": "0.0.0-load", "link_version": "0.0.0-load", "arch": "amd64", "resources": n.resources()})
			} else {
				n.send("resources", n.resources())
			}
		}
	}
}

func (n *FakeNode) readLoop(ctx context.Context) {
	for {
		_, data, err := n.conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				n.dropped.Store(true)
			}
			return
		}
		n.Frames.Add(1)
		var f Frame
		if json.Unmarshal(data, &f) != nil {
			continue
		}
		switch f.Type {
		case "ping":
			n.send("pong", struct{}{})
		case "push_secret", "delete_secret", "push_config":
			if f.Type != "push_config" {
				n.ack(f.ID, true, "")
			}
		case "run":
			var r struct {
				TaskID   string `json:"task_id"`
				ThreadID string `json:"thread_id"`
			}
			_ = json.Unmarshal(f.Data, &r)
			n.ack(f.ID, true, "")
			n.Runs.Add(1)
			go n.streamRun(r.TaskID)
		case "update":
			n.ack(f.ID, false, "load test node does not update")
		}
	}
}

func (n *FakeNode) event(taskID, kind string, payload any) {
	n.send("event", map[string]any{"task_id": taskID, "kind": kind, "payload": payload})
}

// streamRun behaves like the agent: running -> N streamed deltas -> message -> done.
func (n *FakeNode) streamRun(taskID string) {
	n.event(taskID, "task_update", map[string]any{"status": "running"})
	msgID := "a" + randHex(6)
	for i := 0; i < n.RunDeltas; i++ {
		n.event(taskID, "delta", map[string]any{"message_id": msgID, "text": "token "})
	}
	n.event(taskID, "step", map[string]any{"step_id": "s1", "title": "work", "state": "done", "elapsed_ms": 5})
	n.event(taskID, "message", map[string]any{"id": msgID, "content": "synthetic assistant answer for load test " + randHex(8)})
	n.event(taskID, "task_update", map[string]any{"status": "done", "steps_done": 1})
}

func (n *FakeNode) Close() {
	if n.cancel != nil {
		n.cancel()
	}
	if n.conn != nil {
		_ = n.conn.CloseNow()
	}
}

// ---------- sync websocket (browser) ----------

type SyncClient struct {
	u       *VU
	conn    *websocket.Conn
	cancel  context.CancelFunc
	Events  atomic.Int64
	LastSeq atomic.Int64
	Err     atomic.Value
	Done    chan struct{} // closed when replay finished (or failed)
}

// OpenSync dials /api/sync, sends last_seq_id and consumes events in the
// background. Metrics: ws connect (HTTP upgrade), first event, replay complete
// (until seq >= wantHead). wantHead==0 skips replay accounting.
func (h *Harness) OpenSync(ctx context.Context, u *VU, lastSeq, wantHead int64, prefix string, trackChat bool) (*SyncClient, error) {
	sc := &SyncClient{u: u, Done: make(chan struct{})}
	hdr := http.Header{}
	hdr.Set("Cookie", cookieName+"="+u.Cookie)
	hdr.Set("X-Forwarded-For", u.IP)
	mode := websocket.CompressionDisabled
	if h.compress {
		mode = websocket.CompressionContextTakeover // what browsers negotiate
	}
	t0 := time.Now()
	cctx, cancel := context.WithCancel(context.Background())
	sc.cancel = cancel
	conn, _, err := websocket.Dial(ctx, h.hub.WSBase+"/api/sync", &websocket.DialOptions{HTTPHeader: hdr, CompressionMode: mode, HTTPClient: h.wsHTTP})
	if err != nil {
		h.rec.Add(prefix+"WS /api/sync connect", time.Since(t0), "dial: "+shortErr(err))
		cancel()
		close(sc.Done)
		return nil, err
	}
	h.rec.Add(prefix+"WS /api/sync connect", time.Since(t0), "")
	conn.SetReadLimit(4 << 20)
	sc.conn = conn
	if err := wsjson.Write(ctx, conn, map[string]int64{"last_seq_id": lastSeq}); err != nil {
		h.rec.Add(prefix+"WS /api/sync replay complete", time.Since(t0), "send: "+shortErr(err))
		cancel()
		close(sc.Done)
		return nil, err
	}
	go func() {
		first, complete := false, wantHead == 0
		if complete {
			close(sc.Done)
		}
		for {
			_, data, err := conn.Read(cctx)
			if err != nil {
				if !complete {
					sc.Err.Store(err)
					h.rec.Add(prefix+"WS /api/sync replay complete", time.Since(t0), "read: "+shortErr(err))
					close(sc.Done)
				} else if cctx.Err() == nil {
					sc.Err.Store(err)
				}
				return
			}
			var ev struct {
				Seq     int64           `json:"seq_id"`
				Kind    string          `json:"kind"`
				Payload json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(data, &ev) != nil {
				continue
			}
			sc.Events.Add(1)
			sc.LastSeq.Store(ev.Seq)
			if !first {
				first = true
				h.rec.Add(prefix+"WS /api/sync first event", time.Since(t0), "")
			}
			if !complete && ev.Seq >= wantHead {
				complete = true
				h.rec.Add(prefix+"WS /api/sync replay complete", time.Since(t0), "")
				close(sc.Done)
			}
			if trackChat && complete && (ev.Kind == "delta" || ev.Kind == "task_update") {
				h.chatEvent(ev.Kind, ev.Payload)
			}
		}
	}()
	return sc, nil
}

func (h *Harness) chatEvent(kind string, payload json.RawMessage) {
	var p struct {
		TaskID string `json:"task_id"`
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return
	}
	id := p.TaskID
	if kind == "task_update" {
		id = p.ID
	}
	if id == "" {
		return
	}
	// Record arrival times regardless of whether the POST response has been
	// read yet (the node can stream before the client sees the 202).
	now := time.Now()
	h.chatMu.Lock()
	t := h.chat[id]
	if t == nil {
		t = &chatTrack{}
		h.chat[id] = t
	}
	if kind == "delta" && t.first.IsZero() {
		t.first = now
	}
	if kind == "task_update" && p.Status == "done" {
		t.done = now
	}
	h.chatMu.Unlock()
}

// chatTimes returns (first delta, done) arrival times for a task, zero if unseen.
func (h *Harness) chatTimes(id string) (time.Time, time.Time) {
	h.chatMu.Lock()
	defer h.chatMu.Unlock()
	t := h.chat[id]
	if t == nil {
		return time.Time{}, time.Time{}
	}
	return t.first, t.done
}

func (h *Harness) chatForget(id string) {
	h.chatMu.Lock()
	delete(h.chat, id)
	h.chatMu.Unlock()
}

func (s *SyncClient) Close() {
	if s == nil {
		return
	}
	s.cancel()
	if s.conn != nil {
		_ = s.conn.CloseNow()
	}
}

// add records a sample unless op is "" (quiet polling calls).
func (h *Harness) add(op string, d time.Duration, errKind string) {
	if op != "" {
		h.rec.Add(op, d, errKind)
	}
}
