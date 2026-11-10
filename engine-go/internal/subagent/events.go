package subagent

import (
	"encoding/json"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// Node lifecycle states carried in a status SyncEvent payload.
const (
	stateRunning = "running"
	stateDone    = "done"
	stateError   = "error"
	stateSkipped = "skipped" // a dependency failed, so this node never ran
)

// deltaPayload is the JSON body of a "subagent_delta" SyncEvent: a chunk of a
// node's streamed output. Clients append these to the matching node card.
type deltaPayload struct {
	NodeID string `json:"node_id"`
	Text   string `json:"text"`
}

// statusPayload is the JSON body of a "status" SyncEvent: a node's lifecycle
// transition. Err is set only when State == stateError/stateSkipped.
type statusPayload struct {
	NodeID string `json:"node_id"`
	Goal   string `json:"goal,omitempty"`
	State  string `json:"state"`
	Err    string `json:"error,omitempty"`
}

// emitter serializes a node's progress into contracts.SyncEvents and hands them
// to the caller-supplied sink. The sink itself must be safe for concurrent use
// (many nodes emit at once); emitter adds no locking of its own.
type emitter struct {
	sink func(contracts.SyncEvent)
}

func newEmitter(sink func(contracts.SyncEvent)) emitter {
	if sink == nil {
		sink = func(contracts.SyncEvent) {}
	}
	return emitter{sink: sink}
}

func (e emitter) event(kind string, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		// Payloads are small fixed structs; marshalling cannot realistically
		// fail. Drop the event rather than panic in a worker goroutine.
		return
	}
	e.sink(contracts.SyncEvent{
		Kind:      kind,
		Payload:   body,
		CreatedAt: time.Now().UTC(),
	})
}

func (e emitter) delta(nodeID, text string) {
	if text == "" {
		return
	}
	e.event("subagent_delta", deltaPayload{NodeID: nodeID, Text: text})
}

func (e emitter) status(nodeID, goal, state, errMsg string) {
	e.event("status", statusPayload{NodeID: nodeID, Goal: goal, State: state, Err: errMsg})
}
