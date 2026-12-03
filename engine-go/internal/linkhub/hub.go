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

const (
	maxAckError = 500              // chars of a node-supplied ack error that are kept
	dropWindow  = 30 * time.Second // how long a Drop blocks a racing connect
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
	// IssueMCPToken mints the node's connector token on every (re)connect; with
	// MCPURL set, push_config then carries mcp:{url, token}. Both nil/empty: no mcp.
	IssueMCPToken func(ctx context.Context, userID, nodeID string) (string, error)
	// RevokeMCPToken drops a node's connector token (Drop).
	RevokeMCPToken func(nodeID string)
	// MCPURL is the hub's MCP endpoint ("<public url>/api/mcp").
	MCPURL string
	// OfflineGrace is how long a disconnected node may stay away before its
	// unfinished tasks are failed (default 2 min).
	OfflineGrace time.Duration
}

// Hub is the registry of live node connections.
type Hub struct {
	st  contracts.Store
	opt Options

	mu    sync.Mutex
	conns map[string]*conn // nodeID -> live connection
	// dropped holds the time of the last Drop per node: a tombstone against a
	// connect that passed authentication before the node was removed/suspended.
	dropped map[string]time.Time
	// offlineAt marks the last disconnect per node while its grace timer runs;
	// a reconnect deletes it, which cancels the pending task reconcile.
	offlineAt map[string]time.Time
	// capacity is each connected node's latest heartbeat capacity (contract 6.1); in memory
	// only, dropped when the node's connection ends.
	capacity map[string]contracts.NodeCapacity

	handler   atomic.Pointer[handlerBox]
	helloHook atomic.Pointer[HelloHook]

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
	if opt.OfflineGrace <= 0 {
		opt.OfflineGrace = 2 * time.Minute
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{st: st, opt: opt, conns: make(map[string]*conn), dropped: map[string]time.Time{}, offlineAt: map[string]time.Time{}, capacity: map[string]contracts.NodeCapacity{}, bgCtx: ctx, bgCancel: cancel}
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

// Capacity is the node's latest heartbeat capacity (contract 6.1). ok is false when the node
// is offline or its link has not reported one (older link).
func (h *Hub) Capacity(nodeID string) (contracts.NodeCapacity, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.capacity[nodeID]
	return c, ok
}

// setCapacity records a heartbeat's capacity for the connection's node, if c is still the
// node's live connection (a replaced connection must not overwrite the new one's load).
func (h *Hub) setCapacity(c *conn, capa contracts.NodeCapacity) {
	h.mu.Lock()
	if h.conns[c.nodeID] == c {
		h.capacity[c.nodeID] = capa
	}
	h.mu.Unlock()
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
	h.mu.Lock()
	now := time.Now()
	for id, at := range h.dropped {
		if now.Sub(at) > dropWindow {
			delete(h.dropped, id)
		}
	}
	h.dropped[nodeID] = now
	delete(h.offlineAt, nodeID)
	c := h.conns[nodeID]
	h.mu.Unlock()
	if h.opt.RevokeMCPToken != nil {
		h.opt.RevokeMCPToken(nodeID)
	}
	if c != nil {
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
	if capa, ok := h.Capacity(nodeID); ok {
		n.Capacity = &capa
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
		if _, err := c.send(ctx, wire.FramePushConfig, c.withMCP(data)); err != nil {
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
	// Node-supplied text is bounded before it is stored and broadcast.
	ackErr := clip(ack.Error, maxAckError)
	if err := h.st.AckSecret(ctx, c.userID, c.nodeID, secretID, ack.OK, ackErr); err != nil {
		if !errors.Is(err, contracts.ErrNotFound) {
			log.Printf("linkhub: record secret ack: %v", err)
		}
		return
	}
	p := map[string]any{"secret_id": secretID, "node_id": c.nodeID, "ok": ack.OK}
	if !ack.OK && ackErr != "" {
		p["error"] = ackErr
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
	// Checked and registered in one critical section with Drop: a connect either
	// is closed by Drop (registered before it) or sees the tombstone (after it).
	if at, ok := h.dropped[node.ID]; ok && time.Since(at) < dropWindow {
		h.mu.Unlock()
		cancel()
		_ = ws.Close(websocket.StatusPolicyViolation, "node removed")
		return nil
	}
	old := h.conns[node.ID]
	h.conns[node.ID] = c
	delete(h.offlineAt, node.ID) // back in time: no task reconcile
	connStart := time.Now()
	h.mu.Unlock()
	if old != nil {
		old.close()
	}
	h.issueMCP(ctx, c, connStart)

	prev := node.Status
	now := time.Now().UTC()
	patch := contracts.NodePatch{LastSeen: &now}
	// An update in progress ends when the update scheduler says so, not when
	// the link reconnects after its own restart.
	if prev != contracts.NodeStatusUpdating {
		online := contracts.NodeStatusOnline
		patch.Status = &online
	}
	if _, err := h.st.UpdateNode(ctx, node.UserID, node.ID, patch); err != nil {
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
			_, _ = c.send(h.bgCtx, wire.FramePushConfig, c.withMCP(cfg))
		}
	}()
	go c.pingLoop(ctx)

	c.readLoop(ctx)

	{
		fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
		h.flushDeltas(fctx, c) // text received before the link dropped
		fcancel()
	}
	cancel()
	_ = ws.CloseNow()
	h.mu.Lock()
	current := h.conns[node.ID] == c
	if current {
		delete(h.conns, node.ID)
		delete(h.capacity, node.ID) // an offline server has no free slots to offer
	}
	h.mu.Unlock()
	c.failAcks()
	if current && h.bgCtx.Err() == nil {
		h.scheduleReconcile(node.UserID, node.ID)
		off := contracts.NodeStatusOffline
		bg, bgCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer bgCancel()
		if _, err := h.st.UpdateNode(bg, node.UserID, node.ID, contracts.NodePatch{Status: &off}); err == nil {
			h.EmitNodeStatus(bg, node.UserID, node.ID, "", "")
			// A reconnect may have registered (and written online) while the
			// offline write was in flight; put its status back.
			if h.IsOnline(node.ID) {
				on := contracts.NodeStatusOnline
				if _, err := h.st.UpdateNode(bg, node.UserID, node.ID, contracts.NodePatch{Status: &on}); err == nil {
					h.EmitNodeStatus(bg, node.UserID, node.ID, "", "")
				}
			}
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
	lastHello time.Time
	closeOnce sync.Once
	mcp       *wire.MCPConfig // this node's connector endpoint + token (nil: none)

	dmu    sync.Mutex // guards pend and dtimer (delta coalescing, events.go)
	pend   map[string]*pendingDelta
	dtimer *time.Timer
	fmu    sync.Mutex            // serializes flushDeltas so emitted order matches arrival order
	tcache map[string]cachedTask // task lookups for delta ingest (guarded by dmu)
	// live step output rate window (liveout.go; guarded by dmu)
	liveAt time.Time
	liveN  int
}

// withMCP returns d with this connection's connector endpoint attached.
func (c *conn) withMCP(d wire.PushConfigData) wire.PushConfigData {
	c.mu.Lock()
	d.MCP = c.mcp
	c.mu.Unlock()
	return d
}

// issueMCP mints the node's connector token for this connection (rotating the
// previous one). A Drop that raced the connect revokes it again.
func (h *Hub) issueMCP(ctx context.Context, c *conn, connStart time.Time) {
	if h.opt.IssueMCPToken == nil || h.opt.MCPURL == "" {
		return
	}
	tok, err := h.opt.IssueMCPToken(ctx, c.userID, c.nodeID)
	if err != nil {
		log.Printf("linkhub: connector token for %s: %v", c.nodeID, err)
		return
	}
	c.mu.Lock()
	c.mcp = &wire.MCPConfig{URL: h.opt.MCPURL, Token: tok}
	c.mu.Unlock()
	h.mu.Lock()
	at, dropped := h.dropped[c.nodeID]
	h.mu.Unlock()
	if dropped && !at.Before(connStart) {
		c.mu.Lock()
		c.mcp = nil
		c.mu.Unlock()
		if h.opt.RevokeMCPToken != nil {
			h.opt.RevokeMCPToken(c.nodeID)
		}
	}
}

// taskFailer is implemented by the orchestrator (orch.Orch.Fail): it marks the
// task failed, tells clients and releases the project lock.
type taskFailer interface {
	Fail(userID string, t contracts.Task, msg string)
}

// scheduleReconcile fails the node's unfinished tasks if it has not come back
// within OfflineGrace.
func (h *Hub) scheduleReconcile(userID, nodeID string) {
	mark := time.Now()
	h.mu.Lock()
	h.offlineAt[nodeID] = mark
	h.mu.Unlock()
	h.bg.Add(1)
	go func() {
		defer h.bg.Done()
		t := time.NewTimer(h.opt.OfflineGrace)
		defer t.Stop()
		select {
		case <-t.C:
		case <-h.bgCtx.Done():
			return
		}
		h.mu.Lock()
		cur, ok := h.offlineAt[nodeID]
		_, online := h.conns[nodeID]
		if ok && cur.Equal(mark) {
			delete(h.offlineAt, nodeID)
		} else {
			ok = false
		}
		h.mu.Unlock()
		if !ok || online {
			return
		}
		h.failNodeTasks(userID, nodeID)
	}()
}

func (h *Hub) failNodeTasks(userID, nodeID string) {
	h.failNodeTasksWhere(userID, nodeID, "server went offline", nil)
}

// failNodeTasksWhere fails the node's unfinished tasks (running, waiting, and
// queued chats already handed to the node) that match keep (nil = all).
func (h *Hub) failNodeTasksWhere(userID, nodeID, msg string, keep func(contracts.Task) bool) {
	f, ok := h.hdl().(taskFailer)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(h.bgCtx, 30*time.Second)
	defer cancel()
	for _, status := range []string{contracts.TaskRunning, contracts.TaskWaiting, contracts.TaskQueued} {
		list, err := h.st.ListTasks(ctx, userID, status)
		if err != nil {
			log.Printf("linkhub: reconcile tasks of %s: %v", nodeID, err)
			continue
		}
		for _, t := range list {
			if t.NodeID != nodeID {
				continue
			}
			// A queued task with a project waits for the project lock; only a quick
			// chat (no project) has been dispatched to the node.
			if status == contracts.TaskQueued && t.ProjectID != "" {
				continue
			}
			if keep == nil || keep(t) {
				f.Fail(userID, t, msg)
			}
		}
	}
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
		if c.hub.readPV(c, f) { // Private Vault frames (pvault_frames.go)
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

// HelloInfo is what a node reports in its hello frame (besides resources).
type HelloInfo struct {
	AgentVersion string
	LinkVersion  string
	Arch         string // optional: "amd64" or "arm64"
	// v3.3: protocol version (0 = 1), capabilities and the versions the node reports as failed.
	Protocol     int
	Caps         []string
	UpdateFailed map[string]string
	// HostSHA is the sha256 of the installer the node last applied ("" = unknown or old link).
	HostSHA string
}

// HelloHook is called in the background after each stored hello.
type HelloHook func(userID, nodeID string, info HelloInfo)

// SetHelloHook installs (or, with nil, removes) the hello hook.
func (h *Hub) SetHelloHook(f HelloHook) {
	if f == nil {
		h.helloHook.Store(nil)
		return
	}
	h.helloHook.Store(&f)
}

// Done is closed when the hub is closed.
func (h *Hub) Done() <-chan struct{} { return h.bgCtx.Done() }
