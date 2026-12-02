package httpapi

import (
	"context"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestBotPairLinks(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("pair@example.com")
	other := b.register("pair2@example.com")
	mk := func(tok, name string) string {
		m := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": name}), "create bot "+name)
		return m["bot"].(map[string]any)["id"].(string)
	}
	ada, bo, cy := mk(tok, "Ada"), mk(tok, "Bo"), mk(tok, "Cy")
	foreign := mk(other, "Zed")
	uid := userIDOfStr(t, b, tok)
	ms := b.st.(contracts.BotMsgStore)
	ctx := context.Background()
	now := time.Now().UTC()
	add := func(from, to, kind, text string, age time.Duration) {
		t.Helper()
		if _, _, err := ms.CreateBotLink(ctx, contracts.BotLink{UserID: uid, FromBotID: from, ToBotID: to, Kind: kind, Text: text,
			CreatedAt: now.Add(-age)}); err != nil {
			t.Fatal(err)
		}
	}
	add(ada, bo, contracts.BotLinkMessage, "ping", 3*time.Minute)
	add(bo, ada, contracts.BotLinkReply, "pong", 2*time.Minute)
	add(ada, cy, contracts.BotLinkMessage, "not for bo", time.Minute)
	add(ada, bo, contracts.BotLinkMessage, "again", time.Minute)

	texts := func(m map[string]any) string {
		s := ""
		for _, x := range m["links"].([]any) {
			s += x.(map[string]any)["text"].(string) + ","
		}
		return s
	}
	m := b.must(200, b.call("GET", "/api/bots/"+ada+"/links?with="+bo, tok, nil), "pair")
	if got := texts(m); got != "ping,pong,again," {
		t.Fatalf("ada-bo = %q", got)
	}
	if got := texts(b.must(200, b.call("GET", "/api/bots/"+bo+"/links?with="+ada+"&limit=2", tok, nil), "reverse limited")); got != "pong,again," {
		t.Fatalf("bo-ada limit 2 = %q", got)
	}
	if got := texts(b.must(200, b.call("GET", "/api/bots/"+bo+"/links?with="+cy, tok, nil), "empty pair")); got != "" {
		t.Fatalf("bo-cy = %q", got)
	}
	b.wantErr(400, "invalid_request", b.call("GET", "/api/bots/"+ada+"/links", tok, nil), "no with")
	b.wantErr(400, "invalid_request", b.call("GET", "/api/bots/"+ada+"/links?with="+ada, tok, nil), "self")
	b.wantErr(400, "invalid_request", b.call("GET", "/api/bots/"+ada+"/links?with="+bo+"&limit=0", tok, nil), "bad limit")
	b.wantErr(404, "not_found", b.call("GET", "/api/bots/"+ada+"/links?with="+foreign, tok, nil), "foreign bot")
	b.wantErr(404, "not_found", b.call("GET", "/api/bots/"+ada+"/links?with=nope", tok, nil), "unknown bot")
	b.wantErr(404, "not_found", b.call("GET", "/api/bots/"+ada+"/links?with="+bo, other, nil), "another user")
}
