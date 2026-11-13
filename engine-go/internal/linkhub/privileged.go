package linkhub

import (
	"encoding/json"
	"sync"

	"github.com/synus/hub/internal/wire"
)

// Privileged approvals (decision 1: every root action needs a once/deny answer in chat).
//
// The approval_request event of kind "privileged" is relayed to the thread unchanged (relayEvent). The
// hub also remembers the ids so the respond endpoint can refuse "session"/"always" for them before
// they reach the node (the node refuses them too; this is the second lock).

const maxPrivApprovals = 4096

type privSet struct {
	mu    sync.Mutex
	ids   map[string]struct{}
	order []string
}

var privSets sync.Map // *Hub -> *privSet

func (h *Hub) privSet() *privSet {
	if v, ok := privSets.Load(h); ok {
		return v.(*privSet)
	}
	v, _ := privSets.LoadOrStore(h, &privSet{ids: map[string]struct{}{}})
	return v.(*privSet)
}

func privKey(taskID, approvalID string) string { return taskID + "\x00" + approvalID }

// notePrivileged records an approval_request payload when it is a privileged one.
func (h *Hub) notePrivileged(taskID string, payload map[string]json.RawMessage) {
	var kind, id string
	_ = json.Unmarshal(payload["kind"], &kind)
	if kind != wire.ApprovalKindPrivileged {
		return
	}
	_ = json.Unmarshal(payload["approval_id"], &id)
	if id == "" {
		return
	}
	s := h.privSet()
	s.mu.Lock()
	defer s.mu.Unlock()
	k := privKey(taskID, id)
	if _, ok := s.ids[k]; ok {
		return
	}
	for len(s.order) >= maxPrivApprovals {
		delete(s.ids, s.order[0])
		s.order = s.order[1:]
	}
	s.ids[k] = struct{}{}
	s.order = append(s.order, k)
}

// IsPrivilegedApproval reports whether the approval card is a root-broker request.
func (h *Hub) IsPrivilegedApproval(taskID, approvalID string) bool {
	s := h.privSet()
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ids[privKey(taskID, approvalID)]
	return ok
}
