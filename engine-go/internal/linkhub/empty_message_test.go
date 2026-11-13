package linkhub

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// A node's blank assistant message is dropped; a real one is stored.
func TestEmptyAssistantMessageDropped(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	task, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	for _, content := range []string{"", "   \n\t"} {
		payload, _ := json.Marshal(map[string]string{"id": "m-empty", "content": content})
		f.hub.storeMessage(ctx, c, task, payload)
	}
	if got, _ := f.st.ListMessages(ctx, f.user.ID, th.ID); len(got) != 0 {
		t.Fatalf("blank assistant message was stored: %+v", got)
	}
	payload, _ := json.Marshal(map[string]string{"id": "m-real", "content": "hello"})
	f.hub.storeMessage(ctx, c, task, payload)
	if got, _ := f.st.ListMessages(ctx, f.user.ID, th.ID); len(got) != 1 || got[0].Content != "hello" {
		t.Fatalf("messages = %+v", got)
	}
}
