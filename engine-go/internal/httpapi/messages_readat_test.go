package httpapi

import (
	"context"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// A message the agent read mid-run keeps its "read" time after a reload (GET messages).
func TestListMessagesKeepsReadAt(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("read@example.com")
	_, me := e.do("GET", "/api/me", tok, nil)
	uid := me["user"].(map[string]any)["id"].(string)
	thread := e.newThread(tok, map[string]any{})
	ctx := context.Background()
	if err := e.st.SaveMessage(ctx, uid, contracts.Message{ID: "m-read", ThreadID: thread, Role: "user", Content: "steer", TaskID: "t-read", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	if marked, err := e.st.MarkMessagesRead(ctx, uid, thread, "t-read", []string{"m-read"}, at); err != nil || len(marked) != 1 {
		t.Fatalf("mark read: %v %v", marked, err)
	}
	code, m := e.do("GET", "/api/threads/"+thread+"/messages", tok, nil)
	e.expectStatus(200, "", code, m, "list")
	msgs := m["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["read_at"] != float64(at.Unix()) {
		t.Fatalf("messages = %v", msgs)
	}
}
