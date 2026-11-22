package linkhub

import (
	"context"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// An agent_finished with error_code provider_side_tools marks the exact model
// (and key) as unreliable; other finishes leave no mark.
func TestAgentFinishedRecordsUnreliableToolMark(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	task, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t",
		Model: "gpt-6-sol", ModelSecretID: "inferai"})
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	fin := func(agent, model, code string) {
		f.hub.handleEvent(ctx, c, eventFrame(task.ID, wire.KindAgentFinished, map[string]any{
			"agent_id": agent, "status": "failed", "error": "x", "error_code": code, "model": model}))
	}
	fin("sa1", "gpt-6-sol", CodeProviderSideTools)
	fin("sa2", "claude-opus-5-5", CodeProviderSideTools)
	fin("sa3", "glm-5.3-flash", "")
	marks, err := f.st.(interface {
		UnreliableToolModels(context.Context, string, time.Time) (map[[2]string]int, error)
	}).UnreliableToolModels(ctx, f.user.ID, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := map[[2]string]int{{"inferai", "gpt-6-sol"}: 1, {"", "claude-opus-5-5"}: 1}
	if len(marks) != len(want) {
		t.Fatalf("marks = %v, want %v", marks, want)
	}
	for k, n := range want {
		if marks[k] != n {
			t.Fatalf("marks = %v, want %v", marks, want)
		}
	}
}
