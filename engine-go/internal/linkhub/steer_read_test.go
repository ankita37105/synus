package linkhub

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// A node's steer_read event stamps read_at on the user messages of that task only,
// emits message_read once, and cannot touch other tasks', assistant or foreign messages.
func TestSteerReadMarksOnlyOwnTaskUserMessages(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	task, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "o"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: "some-other-node", Title: "f"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-time.Minute)
	for _, m := range []contracts.Message{
		{ID: "m-own", ThreadID: th.ID, Role: "user", Content: "a", TaskID: task.ID, CreatedAt: now},
		{ID: "m-own2", ThreadID: th.ID, Role: "user", Content: "b", TaskID: task.ID, CreatedAt: now},
		{ID: "m-other", ThreadID: th.ID, Role: "user", Content: "c", TaskID: other.ID, CreatedAt: now},
		{ID: "m-asst", ThreadID: th.ID, Role: "assistant", Content: "d", TaskID: task.ID, CreatedAt: now},
		{ID: "m-foreign", ThreadID: th.ID, Role: "user", Content: "e", TaskID: foreign.ID, CreatedAt: now},
	} {
		if err := f.st.SaveMessage(ctx, f.user.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	send := func(taskID string, ids ...string) {
		payload, _ := json.Marshal(map[string]any{"message_ids": ids, "at": time.Now().UnixMilli()})
		data, _ := json.Marshal(eventIn{TaskID: taskID, Kind: wire.KindSteerRead, Payload: payload})
		f.hub.handleEvent(ctx, c, data)
	}
	readIDs := func() map[string]bool {
		got, _ := f.st.ListMessages(ctx, f.user.ID, th.ID)
		out := map[string]bool{}
		for _, m := range got {
			if m.ReadAt != nil {
				out[m.ID] = true
			}
		}
		return out
	}
	countRead := func() int {
		evs, _ := f.st.EventsSince(ctx, f.user.ID, 0)
		n := 0
		for _, e := range evs {
			if e.Kind == wire.KindMessageRead {
				n++
			}
		}
		return n
	}

	// A task of another node: dropped entirely.
	send(foreign.ID, "m-foreign")
	if len(readIDs()) != 0 || countRead() != 0 {
		t.Fatalf("foreign task marked something: %v", readIDs())
	}
	// Own task, with ids of another task, an assistant message and an unknown id mixed in.
	send(task.ID, "m-own", "m-other", "m-asst", "m-foreign", "nope")
	if got := readIDs(); len(got) != 1 || !got["m-own"] {
		t.Fatalf("read = %v, want only m-own", got)
	}
	if countRead() != 1 {
		t.Fatalf("message_read events = %d", countRead())
	}
	evs, _ := f.st.EventsSince(ctx, f.user.ID, 0)
	for _, e := range evs {
		if e.Kind != wire.KindMessageRead {
			continue
		}
		var p struct {
			TaskID, ThreadID string
			MessageIDs       []string `json:"message_ids"`
			ReadAt           int64    `json:"read_at"`
		}
		if err := json.Unmarshal(e.Payload, &p); err != nil || len(p.MessageIDs) != 1 || p.MessageIDs[0] != "m-own" || p.ReadAt == 0 {
			t.Fatalf("message_read payload: %s", e.Payload)
		}
	}
	// Repeat: already read, no second event; a second message still works.
	send(task.ID, "m-own")
	if countRead() != 1 {
		t.Fatalf("repeat emitted again: %d", countRead())
	}
	send(task.ID, "m-own2")
	if got := readIDs(); len(got) != 2 || !got["m-own2"] || countRead() != 2 {
		t.Fatalf("second: %v %d", got, countRead())
	}
}
