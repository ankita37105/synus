package sync

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/synus/hub/internal/contracts"
	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

const (
	// initReadTimeout bounds how long we wait for the client's opening
	// {"last_seq_id":N} frame before giving up on the connection.
	initReadTimeout = 15 * time.Second
	// writeTimeout bounds a single frame write; a client slower than this is
	// treated as dead and the connection is torn down.
	writeTimeout = 10 * time.Second
	// readLimit caps inbound frame size. Clients only ever send the small
	// handshake object; anything larger is abuse.
	readLimit = 1 << 16 // 64 KiB
)

// hello is the opening frame a client sends on connect.
type hello struct {
	LastSeqID int64 `json:"last_seq_id"`
}

// headFrame is sent once after the client's hello, before replay. It has no
// "kind", which is how clients tell it from an event.
type headFrame struct {
	HeadSeqID int64 `json:"head_seq_id"`
}

// headSeqer is implemented by stores that can report the max seq_id cheaply.
type headSeqer interface {
	HeadSeq(ctx context.Context, userID string) (int64, error)
}

// headSeq returns the user's highest seq_id (0 when there are no events). Stores
// without HeadSeq fall back to scanning the whole log.
func headSeq(ctx context.Context, store contracts.EventStore, userID string) (int64, error) {
	if hs, ok := store.(headSeqer); ok {
		return hs.HeadSeq(ctx, userID)
	}
	evs, err := store.EventsSince(ctx, userID, 0)
	if err != nil {
		return 0, err
	}
	var max int64
	for _, e := range evs {
		if e.SeqID > max {
			max = e.SeqID
		}
	}
	return max, nil
}

// wireEvent is the on-the-wire shape of a SyncEvent. Payload is passed through
// as raw JSON rather than re-encoded, and renders as `null` when empty.
type wireEvent struct {
	SeqID     int64           `json:"seq_id"`
	ThreadID  string          `json:"thread_id"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

// ServeWS upgrades an HTTP request to a sync WebSocket for userID.
//
// Protocol: the client first sends {"last_seq_id":N}. The hub answers with
// {"head_seq_id":M} (the user's current max seq_id), then replays every
// stored event with seq_id > N from the user's vault, then subscribes the
// connection to the live fan-out. To close the replay/live gap the connection
// is registered for live events *before* the replay query runs, and any live
// event whose seq_id was already covered by the replay is skipped — so clients
// never miss an event and only ever see monotonically increasing seq_ids.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request, userID string, store contracts.EventStore) error {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionContextTakeover,
	})
	if err != nil {
		return err
	}
	conn.SetReadLimit(readLimit)
	// If we leave via an error path the deferred close reports it; a clean
	// return will already have closed with a normal-closure status.
	defer conn.Close(websocket.StatusInternalError, "sync hub closing")

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// --- handshake ---
	var hi hello
	initCtx, initCancel := context.WithTimeout(ctx, initReadTimeout)
	err = wsjson.Read(initCtx, conn, &hi)
	initCancel()
	if err != nil {
		return err
	}

	// Register for live events first so nothing published during replay is
	// lost. Events overlapping the replay window are filtered out below.
	c := &client{
		userID: userID,
		send:   make(chan contracts.SyncEvent, sendBuffer),
		cancel: cancel,
	}
	h.add(c)
	defer h.remove(c)

	// --- head: tell the client the user's current max seq_id so it can detect
	// a hub reset (its cursor is ahead of the hub's) before any replay. ---
	head, err := headSeq(ctx, store, userID)
	if err != nil {
		return err
	}
	if err := writeJSON(ctx, conn, headFrame{HeadSeqID: head}); err != nil {
		return err
	}

	// --- replay ---
	events, err := store.EventsSince(ctx, userID, hi.LastSeqID)
	if err != nil {
		return err
	}
	lastSent := hi.LastSeqID
	for _, e := range events {
		if err := writeEvent(ctx, conn, e); err != nil {
			return err
		}
		if e.SeqID > lastSent {
			lastSent = e.SeqID
		}
	}

	// --- reader: drain inbound frames so pings are answered and a client
	// close is detected, cancelling the context. ---
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()

	// --- live fan-out ---
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "bye")
			return nil
		case e := <-c.send:
			// Skip events already delivered during replay; seq_ids are
			// monotonic so a simple high-water mark suffices. A seq_id of 0 is
			// an ephemeral live-only event (live step output): never stored,
			// never replayed, always passed through and never moves the mark.
			if e.SeqID > 0 && e.SeqID <= lastSent {
				continue
			}
			if err := writeEvent(ctx, conn, e); err != nil {
				return err
			}
			if e.SeqID > 0 {
				lastSent = e.SeqID
			}
		}
	}
}

// writeJSON sends one frame within the write deadline.
func writeJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return wsjson.Write(wctx, conn, v)
}

// writeEvent marshals and sends a single event within the write deadline.
func writeEvent(ctx context.Context, conn *websocket.Conn, e contracts.SyncEvent) error {
	payload := json.RawMessage(e.Payload)
	if len(payload) == 0 {
		payload = json.RawMessage("null")
	}
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return wsjson.Write(wctx, conn, wireEvent{
		SeqID:     e.SeqID,
		ThreadID:  e.ThreadID,
		Kind:      e.Kind,
		Payload:   payload,
		CreatedAt: e.CreatedAt,
	})
}
