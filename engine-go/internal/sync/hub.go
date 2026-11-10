// Package sync implements the WebSocket sync hub for nx-hub.
//
// Clients connect, announce their last seen seq_id, receive a replay of every
// event newer than that from the per-user vault.db, and are then subscribed to
// a live fan-out of new events for their user. The hub keeps a per-user set of
// live connections guarded by a mutex and never blocks a publisher on a slow
// consumer: a client whose send buffer is full is dropped.
package sync

import (
	stdsync "sync"

	"github.com/nexus/engine/internal/contracts"
)

// sendBuffer bounds how many events may queue for a single connection before
// the connection is considered slow and dropped. Keeping this small protects
// the hub's memory footprint on the target 2 vCPU / 4 GB box.
const sendBuffer = 128

// client is one live WebSocket connection subscribed to a user's event stream.
type client struct {
	userID string
	send   chan contracts.SyncEvent
	// cancel tears down the connection's ServeWS context, unblocking its
	// reader and writer loops so they unregister and close.
	cancel    func()
	closeOnce stdsync.Once
}

// drop asks the connection to shut down. It is safe to call concurrently and
// more than once; only the first call takes effect.
func (c *client) drop() {
	c.closeOnce.Do(c.cancel)
}

// Hub fans events out to every live connection of a user. The zero value is not
// usable; construct one with New.
type Hub struct {
	mu   stdsync.RWMutex
	subs map[string]map[*client]struct{}
}

// New returns a ready-to-use Hub.
func New() *Hub {
	return &Hub{subs: make(map[string]map[*client]struct{})}
}

// Publish fans a new event out to every connected client of userID. It never
// blocks: a client that cannot immediately accept the event is dropped and will
// reconnect and replay from its last seq_id.
func (h *Hub) Publish(userID string, e contracts.SyncEvent) {
	h.mu.RLock()
	set := h.subs[userID]
	var slow []*client
	for c := range set {
		select {
		case c.send <- e:
		default:
			slow = append(slow, c)
		}
	}
	h.mu.RUnlock()

	for _, c := range slow {
		c.drop()
	}
}

// add registers a live connection for its user.
func (h *Hub) add(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.subs[c.userID]
	if set == nil {
		set = make(map[*client]struct{})
		h.subs[c.userID] = set
	}
	set[c] = struct{}{}
}

// remove deregisters a connection, pruning the user's empty set.
func (h *Hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.subs[c.userID]
	if set == nil {
		return
	}
	delete(set, c)
	if len(set) == 0 {
		delete(h.subs, c.userID)
	}
}

// Compile-time assertion that *Hub satisfies the shared Hub contract.
var _ contracts.Hub = (*Hub)(nil)
