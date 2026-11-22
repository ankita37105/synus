package sync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// busQueue bounds how many events may wait to be published to the bus. When the
// bus is slow or down the oldest guarantee is dropped, not the hub: affected
// remote clients catch up by replaying from their last seq_id on reconnect.
// 8192 covers fleet-scale bursts across replicas.
const busQueue = 8192

// Bus is a cross-replica pub/sub transport, one logical channel per user. A
// Valkey implementation is in valkey.go.
type Bus interface {
	// Publish sends payload to every subscriber of userID's channel.
	Publish(ctx context.Context, userID string, payload []byte) error
	// Subscribe delivers payloads for userID to fn until ctx is cancelled or an
	// unrecoverable error occurs. It blocks; the caller retries on error.
	Subscribe(ctx context.Context, userID string, fn func(payload []byte)) error
}

type busMsg struct {
	userID  string
	payload []byte
}

// envelope is the wire format. Origin lets a replica ignore its own messages
// (it already delivered them locally).
type envelope struct {
	Origin string              `json:"o"`
	Event  contracts.SyncEvent `json:"e"`
}

func (h *Hub) startBus() {
	var id [8]byte
	_, _ = rand.Read(id[:])
	h.busID = hex.EncodeToString(id[:])
	h.busOut = make(chan busMsg, busQueue)
	h.busSubs = make(map[string]context.CancelFunc)
	h.busCtx, h.busStop = context.WithCancel(context.Background())
	h.busWG.Add(1)
	go func() {
		defer h.busWG.Done()
		for {
			select {
			case <-h.busCtx.Done():
				return
			case m := <-h.busOut:
				ctx, cancel := context.WithTimeout(h.busCtx, 5*time.Second)
				if err := h.bus.Publish(ctx, m.userID, m.payload); err != nil && h.busCtx.Err() == nil {
					log.Printf("sync: bus publish: %v", err)
				}
				cancel()
			}
		}
	}()
}

// publishRemote queues e for the bus. Never blocks.
func (h *Hub) publishRemote(userID string, e contracts.SyncEvent) {
	if h.bus == nil {
		return
	}
	b, err := json.Marshal(envelope{Origin: h.busID, Event: e})
	if err != nil {
		log.Printf("sync: bus marshal: %v", err)
		return
	}
	select {
	case h.busOut <- busMsg{userID: userID, payload: b}:
	default:
		log.Printf("sync: bus queue full; dropping event %d for other replicas", e.SeqID)
	}
}

// ensureSubLocked starts the user's bus subscription if absent. h.mu is held.
func (h *Hub) ensureSubLocked(userID string) {
	if h.bus == nil {
		return
	}
	if _, ok := h.busSubs[userID]; ok {
		return
	}
	ctx, cancel := context.WithCancel(h.busCtx)
	h.busSubs[userID] = cancel
	h.busWG.Add(1)
	go func() {
		defer h.busWG.Done()
		h.subscribeLoop(ctx, userID)
	}()
}

// dropSubLocked stops the user's bus subscription. h.mu is held.
func (h *Hub) dropSubLocked(userID string) {
	if cancel, ok := h.busSubs[userID]; ok {
		cancel()
		delete(h.busSubs, userID)
	}
}

func (h *Hub) subscribeLoop(ctx context.Context, userID string) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := h.bus.Subscribe(ctx, userID, func(p []byte) { h.deliverRemote(userID, p) })
		if ctx.Err() != nil {
			return
		}
		log.Printf("sync: bus subscribe: %v (retrying)", err)
		if time.Since(start) > 30*time.Second {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// deliverRemote hands a bus message to local clients unless it originated here.
func (h *Hub) deliverRemote(userID string, payload []byte) {
	var env envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		log.Printf("sync: bus: bad message: %v", err)
		return
	}
	if env.Origin == h.busID {
		return
	}
	h.deliver(userID, env.Event)
}

// Close stops the bus goroutines. It is a no-op without a bus and safe to call
// more than once. Live websocket connections are unaffected.
func (h *Hub) Close() {
	if h.bus == nil {
		return
	}
	h.busStop()
	h.busWG.Wait()
	if c, ok := h.bus.(interface{ Close() }); ok {
		c.Close()
	}
}
