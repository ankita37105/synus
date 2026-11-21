package linkhub

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/wire"
)

// fileStores holds each hub's file store (set by the HTTP layer through
// SetFileStore; the Hub struct itself belongs to hub.go).
var fileStores sync.Map // *Hub -> files.Store

// SetFileStore gives the hub the store node uploads land in, so it can check
// and relay `file` events. A nil store turns file events into no-ops.
func (h *Hub) SetFileStore(fs files.Store) {
	if fs == nil {
		fileStores.Delete(h)
		return
	}
	fileStores.Store(h, fs)
}

func (h *Hub) fileStore() files.Store {
	v, ok := fileStores.Load(h)
	if !ok {
		return nil
	}
	return v.(files.Store)
}

// handleFileEvent handles a node `file` event (wire.NodeFileEvent): the node
// already uploaded the file through POST /api/node/files scoped to the task.
// The hub checks the file belongs to this task (and so this node and user),
// then emits the usual {task_id, file} sync event (wire.KindFile), exactly as
// the cloud agent does.
func (h *Hub) handleFileEvent(ctx context.Context, c *conn, task contracts.Task, payload json.RawMessage) {
	fs := h.fileStore()
	if fs == nil {
		return
	}
	var in wire.NodeFileEvent
	if err := json.Unmarshal(payload, &in); err != nil || !files.ValidID(in.FileID) {
		log.Printf("linkhub: node %s sent a malformed file event", c.nodeID)
		return
	}
	if in.TaskID != "" && in.TaskID != task.ID {
		log.Printf("linkhub: node %s file event names another task; dropped", c.nodeID)
		return
	}
	f, _, err := fs.Get(ctx, c.userID, in.FileID)
	if err != nil {
		if !errors.Is(err, files.ErrNotFound) {
			log.Printf("linkhub: node %s file event: %v", c.nodeID, err)
		}
		return
	}
	if f.TaskID != task.ID {
		log.Printf("linkhub: node %s announced a file that is not from task %s; dropped", c.nodeID, task.ID)
		return
	}
	ev := map[string]any{"task_id": task.ID, "file": wire.FileOf(f)}
	if in.AgentID != "" && wire.AgentIDPattern.MatchString(in.AgentID) {
		ev["agent_id"] = in.AgentID
	}
	h.Emit(ctx, c.userID, task.ThreadID, wire.KindFile, ev)
}
