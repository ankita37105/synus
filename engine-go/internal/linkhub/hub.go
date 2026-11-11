// Package linkhub is the hub side of the synus-link protocol (docs/SYNUS-API.md
// "Node daemon"): a registry of connected nodes, request/ack correlation,
// heartbeat and offline detection, and the translation of node events into the
// per-user sync log that browsers replay.
package linkhub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"nhooyr.io/websocket"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Errors returned by Send/Request.
var (
	ErrOffline = errors.New("linkhub: node is not connected")
	ErrTimeout = errors.New("linkhub: node did not answer in time")
)

// Ack is a node's answer to a hub frame.
type Ack struct {
	RefID string          `json:"ref_id"`
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Raw   json.RawMessage `json:"-"`
}

// Options tunes timing; zero values pick production defaults.
type Options struct {
	// Publish fans a persisted event out to live browser clients (may be nil).
	Publish func(userID string, e contracts.SyncEvent)
	// PingEvery is how often the hub sends a ping frame (default 30s).
	PingEvery time.Duration
	// IdleTimeout drops a connection that sent nothing for this long (default 100s).
	IdleTimeout time.Duration
	// AckTimeout bounds waits for node acks by background work (default 30s).
	AckTimeout time.Duration
}

// Hub is the registry of live node connections.
type Hub struct {
	st  contracts.Store
	opt Options

	mu    sync.Mutex
	conns map[string]*conn // nodeID -> live connection

	handler atomic.Pointer[handlerBox]

	bgCtx    context.Context
	bgCancel context.CancelFunc
	bg       sync.WaitGroup
	serving  sync.WaitGroup // ServeNode loops still running
}

// New builds a hub over the store.
func New(st contracts.Store, opt Options) *Hub {
	if opt.PingEvery <= 0 {
		opt.PingEvery = 30 * time.Second
	}
	if opt.IdleTimeout <= 0 {
		opt.IdleTimeout = 100 * time.Second
	}
	if opt.AckTimeout <= 0 {
		opt.AckTimeout = 30 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{st: st, opt: opt, conns: make(map[string]*conn), bgCtx: ctx, bgCancel: cancel}
}

// Close drops every connection and waits for background work.
func (h *Hub) Close() {
	h.bgCancel()
	h.mu.Lock()
	for _, c := range h.conns {
		c.close()
	}
	h.mu.Unlock()
	h.serving.Wait()
	h.bg.Wait()
	if x, ok := h.hdl().(interface{ Close() }); ok {
		x.Close() // the orchestrator's background work
	}
}

// IsOnline reports whether nodeID has a live link connection.
func (h *Hub) IsOnline(nodeID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.conns[nodeID]
	return ok
}

func (h *Hub) get(nodeID string) *conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[nodeID]
}

// onlineOf lists live connections of a user.
func (h *Hub) onlineOf(userID string) []*conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*conn
	for _, c := range h.conns {
		if c.userID == userID {
			out = append(out, c)
		}
	}
	return out
}

// Send writes a frame without waiting for an answer.
func (h *Hub) Send(ctx context.Context, nodeID, typ string, data any) error {
	c := h.get(nodeID)
	if c == nil {
		return ErrOffline
	}
	_, err := c.send(ctx, typ, data)
	return err
}

// Request writes a frame and waits for the node's ack (or timeout/ctx).
func (h *Hub) Request(ctx context.Context, nodeID, typ string, data any, timeout time.Duration) (Ack, error) {
	c := h.get(nodeID)
	if c == nil {
		return Ack{}, ErrOffline
	}
	return c.request(ctx, typ, data, timeout)
}

// RequestAsync sends a frame and calls done (in a background goroutine) with
// the ack or an error. It returns immediately with the send error, if any.
func (h *Hub) RequestAsync(nodeID, typ string, data any, timeout time.Duration, done func(Ack, error)) error {
	c := h.get(nodeID)
	if c == nil {
		return ErrOffline
	}
	id, ch, err := c.sendPending(h.bgCtx, typ, data)
	if err != nil {
		return err
	}
	h.bg.Add(1)
	go func() {
		defer h.bg.Done()
		ack, err := c.wait(h.bgCtx, id, ch, timeout)
		if done != nil {
			done(ack, err)
		}
	}()
	return nil
}

// Drop closes the node's live connection, if any (used when a node is removed).
func (h *Hub) Drop(nodeID string) {
	if c := h.get(nodeID); c != nil {
		c.close()
	}
}

// Emit persists a sync event for the user and fans it out live.
func (h *Hub) Emit(ctx context.Context, userID, threadID, kind string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		log.Printf("linkhub: marshal %s event: %v", kind, err)
		return
	}
	e := contracts.SyncEvent{ThreadID: threadID, Kind: kind, Payload: raw, CreatedAt: time.Now().UTC()}
	seq, err := h.st.AppendEvent(ctx, userID, e)
	if err != nil {
		log.Printf("linkhub: append %s event: %v", kind, err)
		return
	}
	e.SeqID = seq
	if h.opt.Publish != nil {
		h.opt.Publish(userID, e)
	}
}

// EmitNodeStatus publishes a node_status event with the node's current row.
func (h *Hub) EmitNodeStatus(ctx context.Context, userID, nodeID, phase, logLine string) {
	n, err := h.st.GetNode(ctx, userID, nodeID)
	if err != nil {
		return
	}
	p := map[string]any{"node": wire.NodeOf(n)}
	if phase != "" {
		p["phase"] = phase
	}
	if logLine != "" {
		p["log_line"] = logLine
	}
	h.Emit(ctx, userID, "", wire.KindNodeStatus, p)
}

// PushConfig sends the user's current rules + agent name to every online node.
func (h *Hub) PushConfig(ctx context.Context, userID string) {
	data, err := h.configFor(ctx, userID)
	if err != nil {
		log.Printf("linkhub: build config: %v", err)
		return
	}
	for _, c := range h.onlineOf(userID) {
		if _, err := c.send(ctx, wire.FramePushConfig, data); err != nil {
			log.Printf("linkhub: push_config to %s: %v", c.nodeID, err)
		}
	}
}

func (h *Hub) configFor(ctx context.Context, userID string) (wire.PushConfigData, error) {
	rules, err := h.st.GetRules(ctx, userID)
	if err != nil {
		return wire.PushConfigData{}, err
	}
	prof, err := h.st.GetAgentProfile(ctx, userID)
	if err != nil {
		return wire.PushConfigData{}, err
	}
	out := wire.PushConfigData{Rules: make([]wire.Rule, 0, len(rules)), AgentName: prof.Name}
	for _, r := range rules {
		out.Rules = append(out.Rules, wire.Rule{ID: r.ID, Action: r.Action, Mode: r.Mode})
	}
	return out, nil
}

// DeliverPending pushes every un-acked sealed secret to the node if it is online.
func (h *Hub) DeliverPending(nodeID string) {
	c := h.get(nodeID)
	if c == nil {
		return
	}
	h.deliverPending(c)
}

func (h *Hub) deliverPending(c *conn) {
	pend, err := h.st.PendingSecrets(h.bgCtx, c.nodeID)
	if err != nil {
		log.Printf("linkhub: pending secrets for %s: %v", c.nodeID, err)
		return
	}
	for _, ps := range pend {
		if ps.Secret.UserID != c.userID {
			continue
		}
		ps := ps
		data := wire.PushSecretData{SecretID: ps.Secret.ID, Kind: ps.Secret.Kind, Label: ps.Secret.Label, Meta: ps.Secret.Meta, Sealed: ps.Sealed}
		id, ch, err := c.sendPending(h.bgCtx, wire.FramePushSecret, data)
		if err != nil {
			return
		}
		h.bg.Add(1)
		go func() {
			defer h.bg.Done()
			ack, err := c.wait(h.bgCtx, id, ch, h.opt.AckTimeout)
			if err != nil {
				// Ciphertext stays; it is resent on the next (re)connect.
				return
			}
			h.recordSecretAck(c, ps.Secret.ID, ack)
		}()
	}
}

// DeliverDeletes sends every queued delete_secret to the node if it is online.
func (h *Hub) DeliverDeletes(nodeID string) {
	if c := h.get(nodeID); c != nil {
		h.deliverDeletes(c)
	}
}

func (h *Hub) deliverDeletes(c *conn) {
	ids, err := h.st.PendingDeletes(h.bgCtx, c.nodeID)
	if err != nil {
		log.Printf("linkhub: pending deletes for %s: %v", c.nodeID, err)
		return
	}
	for _, sid := range ids {
		sid := sid
		id, ch, err := c.sendPending(h.bgCtx, wire.FrameDeleteSecret, wire.DeleteSecretData{SecretID: sid})
		if err != nil {
			return
		}
		h.bg.Add(1)
		go func() {
			defer h.bg.Done()
			ack, err := c.wait(h.bgCtx, id, ch, h.opt.AckTimeout)
			if err != nil {
				return // stays queued for the next connect
			}
			if !ack.OK {
				// The node no longer has it (or cannot delete it); retrying would loop forever.
				log.Printf("linkhub: node %s could not delete secret %s", c.nodeID, sid)
			}
			_ = h.st.AckDelete(h.bgCtx, c.nodeID, sid)
		}()
	}
}

func (h *Hub) recordSecretAck(c *conn, secretID string, ack Ack) {
	ctx := h.bgCtx
	if err := h.st.AckSecret(ctx, c.userID, c.nodeID, secretID, ack.OK, ack.Error); err != nil {
		if !errors.Is(err, contracts.ErrNotFound) {
			log.Printf("linkhub: record secret ack: %v", err)
		}
		return
	}
	p := map[string]any{"secret_id": secretID, "node_id": c.nodeID, "ok": ack.OK}
	if !ack.OK && ack.Error != "" {
		p["error"] = ack.Error
	}
	h.Emit(ctx, c.userID, "", wire.KindSecretAck, p)
}

// ServeNode upgrades an authenticated node request and runs the link until it
// ends. The caller has already authenticated node via its node token.
func (h *Hub) ServeNode(w http.ResponseWriter, r *http.Request, node contracts.Node) error {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return err
	}
	h.serving.Add(1)
	defer h.serving.Done()
	ws.SetReadLimit(8 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	c := &conn{hub: h, ws: ws, userID: node.UserID, nodeID: node.ID, cancel: cancel, acks: map[string]chan Ack{}}

	h.mu.Lock()
	old := h.conns[node.ID]
	h.conns[node.ID] = c
	h.mu.Unlock()
	if old != nil {
		old.close()
	}

	prev := node.Status
	now := time.Now().UTC()
	online := contracts.NodeStatusOnline
	if _, err := h.st.UpdateNode(ctx, node.UserID, node.ID, contracts.NodePatch{Status: &online, LastSeen: &now}); err != nil {
		log.Printf("linkhub: mark %s online: %v", node.ID, err)
	}
	phase := ""
	if prev == contracts.NodeStatusInstalling {
		phase = "done"
	}
	h.EmitNodeStatus(ctx, node.UserID, node.ID, phase, "")

	// Replay state the node may have missed while away.
	h.bg.Add(1)
	go func() {
		defer h.bg.Done()
		h.deliverDeletes(c)
		h.deliverPending(c)
		if cfg, err := h.configFor(h.bgCtx, c.userID); err == nil {
			_, _ = c.send(h.bgCtx, wire.FramePushConfig, cfg)
		}
	}()
	go c.pingLoop(ctx)

	c.readLoop(ctx)

	cancel()
	_ = ws.CloseNow()
	h.mu.Lock()
	current := h.conns[node.ID] == c
	if current {
		delete(h.conns, node.ID)
	}
	h.mu.Unlock()
	c.failAcks()
	if current && h.bgCtx.Err() == nil {
		off := contracts.NodeStatusOffline
		bg, bgCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer bgCancel()
		if _, err := h.st.UpdateNode(bg, node.UserID, node.ID, contracts.NodePatch{Status: &off}); err == nil {
			h.EmitNodeStatus(bg, node.UserID, node.ID, "", "")
		}
	}
	return nil
}

// ---- connection ----

type conn struct {
	hub    *Hub
	ws     *websocket.Conn
	userID string
	nodeID string
	cancel context.CancelFunc

	mu        sync.Mutex
	acks      map[string]chan Ack
	closed    bool
	lastRes   time.Time
	closeOnce sync.Once
}

func (c *conn) close() {
	c.closeOnce.Do(func() {
		c.cancel()
		_ = c.ws.Close(websocket.StatusNormalClosure, "replaced")
	})
}

func newFrameID() string { return randomUUID() }

func (c *conn) writeFrame(ctx context.Context, f wire.Frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := c.ws.Write(wctx, websocket.MessageText, b); err != nil {
		return fmt.Errorf("linkhub: write: %w", err)
	}
	return nil
}

func (c *conn) send(ctx context.Context, typ string, data any) (string, error) {
	if data == nil {
		data = struct{}{}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	id := newFrameID()
	return id, c.writeFrame(ctx, wire.Frame{ID: id, Type: typ, Data: raw})
}

// sendPending registers the ack channel BEFORE writing so a fast ack is never lost.
func (c *conn) sendPending(ctx context.Context, typ string, data any) (string, chan Ack, error) {
	if data == nil {
		data = struct{}{}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", nil, err
	}
	id := newFrameID()
	ch := make(chan Ack, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return "", nil, ErrOffline
	}
	c.acks[id] = ch
	c.mu.Unlock()
	if err := c.writeFrame(ctx, wire.Frame{ID: id, Type: typ, Data: raw}); err != nil {
		c.dropAck(id)
		return "", nil, err
	}
	return id, ch, nil
}

func (c *conn) dropAck(id string) {
	c.mu.Lock()
	delete(c.acks, id)
	c.mu.Unlock()
}

func (c *conn) wait(ctx context.Context, id string, ch chan Ack, timeout time.Duration) (Ack, error) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case a, ok := <-ch:
		if !ok {
			return Ack{}, ErrOffline
		}
		return a, nil
	case <-t.C:
		c.dropAck(id)
		return Ack{}, ErrTimeout
	case <-ctx.Done():
		c.dropAck(id)
		return Ack{}, ctx.Err()
	}
}

func (c *conn) request(ctx context.Context, typ string, data any, timeout time.Duration) (Ack, error) {
	id, ch, err := c.sendPending(ctx, typ, data)
	if err != nil {
		return Ack{}, err
	}
	return c.wait(ctx, id, ch, timeout)
}

// failAcks wakes every waiter when the connection ends.
func (c *conn) failAcks() {
	c.mu.Lock()
	c.closed = true
	for id, ch := range c.acks {
		close(ch)
		delete(c.acks, id)
	}
	c.mu.Unlock()
}

func (c *conn) resolveAck(a Ack) {
	c.mu.Lock()
	ch, ok := c.acks[a.RefID]
	if ok {
		delete(c.acks, a.RefID)
	}
	c.mu.Unlock()
	if ok {
		ch <- a
	}
}

func (c *conn) pingLoop(ctx context.Context) {
	t := time.NewTicker(c.hub.opt.PingEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := c.send(ctx, wire.FramePing, nil); err != nil {
				c.cancel()
				return
			}
		}
	}
}

func (c *conn) readLoop(ctx context.Context) {
	for {
		rctx, cancel := context.WithTimeout(ctx, c.hub.opt.IdleTimeout)
		_, data, err := c.ws.Read(rctx)
		cancel()
		if err != nil {
			return
		}
		var f wire.Frame
		if err := json.Unmarshal(data, &f); err != nil {
			continue
		}
		c.hub.dispatch(c, f)
	}
}

// Handler receives the link events that need orchestration beyond persisting
// them (docs/SYNUS-API.md "Projects & multi-server"). The hub calls it from its
// read loops, so implementations must not block (do real work in the background).
type Handler interface {
	// TaskFinished: a node moved the task to a final state (first time only).
	TaskFinished(ctx context.Context, userID string, t contracts.Task)
	// TaskSummary: the node's summary for t was stored (t.Summary is set).
	TaskSummary(ctx context.Context, userID string, t contracts.Task)
	// MessageSaved: the hub stored a node-produced assistant message.
	MessageSaved(ctx context.Context, userID string, m contracts.Message)
	// Delegate: a node asked to hand a sub-task to another server. userID and
	// nodeID are those of the authenticated connection; data is the raw frame data.
	Delegate(ctx context.Context, userID, nodeID, frameID string, data json.RawMessage)
}

type handlerBox struct{ h Handler }

// SetHandler installs (or, with nil, removes) the orchestration handler.
func (h *Hub) SetHandler(x Handler) {
	if x == nil {
		h.handler.Store(nil)
		return
	}
	h.handler.Store(&handlerBox{h: x})
}

func (h *Hub) hdl() Handler {
	if b := h.handler.Load(); b != nil {
		return b.h
	}
	return nil
}
