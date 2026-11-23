package orch

// updatehold.go: a server with an update waiting for it gets no new mission
// cycle, so it can go idle and update (else a mission starts its next cycle the
// moment the last one ends and the update never lands).

import (
	"time"

	"github.com/synus/hub/internal/contracts"
)

// updateHoldMax is the longest a mission waits for a server's update before it
// goes on anyway (the update stays queued).
var updateHoldMax = 20 * time.Minute

// UpdateHold is the update scheduler as the mission scheduler sees it.
type UpdateHold interface {
	// UpdatePending: an update is queued or running for the node. A failed
	// update is no longer pending.
	UpdatePending(nodeID string) bool
	// NoteUpdateHold shows the owner why the next cycle waits.
	NoteUpdateHold(userID, nodeID string)
}

type holdState struct {
	since time.Time
	noted bool
}

// SetUpdateHold sets the source of pending server updates (nil: never hold).
func (o *Orch) SetUpdateHold(h UpdateHold) {
	o.mu.Lock()
	o.updateHold = h
	o.mu.Unlock()
}

// holdForUpdate reports whether the next cycle on nodeID must wait for an
// update. It gives up after updateHoldMax of continuous waiting, and starts the
// clock again once the node has no pending update.
func (o *Orch) holdForUpdate(m contracts.Mission, now time.Time) bool {
	o.mu.Lock()
	h := o.updateHold
	o.mu.Unlock()
	if h == nil {
		return false
	}
	rt := o.mrt()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !h.UpdatePending(m.NodeID) {
		delete(rt.holds, m.NodeID)
		return false
	}
	if rt.holds == nil {
		rt.holds = map[string]*holdState{}
	}
	st := rt.holds[m.NodeID]
	if st == nil {
		st = &holdState{since: now}
		rt.holds[m.NodeID] = st
	}
	if now.Sub(st.since) >= updateHoldMax {
		return false // waited long enough; the clock restarts when the update is gone
	}
	if !st.noted {
		st.noted = true
		go h.NoteUpdateHold(m.UserID, m.NodeID)
	}
	return true
}
