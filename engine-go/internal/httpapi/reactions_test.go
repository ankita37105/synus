package httpapi

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestReactions_ToggleListEventAndIsolation(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("react@example.com")
	other := b.register("react2@example.com")
	uid := userOfTok(t, b, tok)
	ctx := context.Background()
	th, err := b.st.CreateThread(ctx, uid, contracts.Thread{Title: "Chat"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m1", "m2"} {
		if err := b.st.SaveMessage(ctx, uid, contracts.Message{ID: id, ThreadID: th.ID, Role: "assistant", Content: "hi", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	path := func(id, e string) string { return "/api/messages/" + id + "/reactions/" + url.PathEscape(e) }

	m := b.must(200, b.call("PUT", path("m1", "👍"), tok, nil), "put")
	rs := m["reactions"].([]any)
	if len(rs) != 1 || rs[0].(map[string]any)["emoji"] != "👍" || rs[0].(map[string]any)["mine"] != true {
		t.Fatalf("reactions = %v", rs)
	}
	b.must(200, b.call("PUT", path("m1", "👍"), tok, nil), "put again is idempotent")
	b.must(200, b.call("PUT", path("m1", "🎉"), tok, nil), "second emoji")
	if evs := b.eventKinds("message_reaction"); len(evs) != 3 || evs[0]["message_id"] != "m1" {
		t.Fatalf("events = %v", evs)
	}

	msgs := b.must(200, b.call("GET", "/api/threads/"+th.ID+"/messages", tok, nil), "list")["messages"].([]any)
	if r1 := msgs[0].(map[string]any)["reactions"].([]any); len(r1) != 2 {
		t.Fatalf("m1 reactions = %v", r1)
	}
	if _, has := msgs[1].(map[string]any)["reactions"]; has {
		t.Fatal("m2 should have no reactions field")
	}

	m = b.must(200, b.call("DELETE", path("m1", "👍"), tok, nil), "delete")
	if rs := m["reactions"].([]any); len(rs) != 1 || rs[0].(map[string]any)["emoji"] != "🎉" {
		t.Fatalf("after delete = %v", rs)
	}

	b.wantErr(400, "invalid_reaction", b.call("PUT", path("m1", "hello"), tok, nil), "text is not an emoji")
	b.wantErr(404, "not_found", b.call("PUT", path("nope", "👍"), tok, nil), "unknown message")
	b.wantErr(404, "not_found", b.call("PUT", path("m1", "👍"), other, nil), "other user's message")
	b.wantErr(401, "unauthorized", b.call("PUT", path("m1", "👍"), "", nil), "anonymous")
}

func TestReactions_RateLimited(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("react-rl@example.com")
	uid := userOfTok(t, b, tok)
	ctx := context.Background()
	th, _ := b.st.CreateThread(ctx, uid, contracts.Thread{Title: "Chat"})
	if err := b.st.SaveMessage(ctx, uid, contracts.Message{ID: "m1", ThreadID: th.ID, Role: "assistant", Content: "hi", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	p := "/api/messages/m1/reactions/" + url.PathEscape("👍")
	for i := 0; i < reactionMax; i++ {
		b.must(200, b.call("PUT", p, tok, nil), "within limit")
	}
	b.wantErr(429, "rate_limited", b.call("PUT", p, tok, nil), "over limit")
}
