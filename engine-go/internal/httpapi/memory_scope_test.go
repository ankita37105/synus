package httpapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Phase 4: memory scope on the node and web endpoints.
func TestMemoryRoutes_Scope(t *testing.T) {
	e := newLLMEnv(t, func(d *Deps) { d.Embedder = memTestEmbedder{} })
	tok := e.user("mem-scope@example.com")
	uid := userIDOf(t, e.e2e, tok)
	n, _ := e.readyNode(tok, "alpha", 5)
	_, lt := e.nodeTokens(n)
	th := e.newThread(tok, map[string]any{"title": "scope"})
	task := e.say(tok, th, map[string]any{"content": "remember my style", "node_id": n.id})
	taskID := task["id"].(string)
	n.ack(n.expect(wire.FrameRun), true, "")
	eventually(t, "task running", func() bool {
		tk, err := e.st.GetTask(context.Background(), uid, taskID)
		return err == nil && tk.Status == contracts.TaskRunning
	})
	bs, ok := any(e.st).(contracts.BotStore)
	if !ok {
		t.Skip("store has no bots")
	}
	bot, err := bs.DefaultBot(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}

	post := func(path, token string, hdr map[string]string, body any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		code, raw := e.call("POST", path, token, hdr, string(b))
		var m map[string]any
		_ = json.Unmarshal([]byte(raw), &m)
		return code, m
	}
	scoped := (&server{signer: newTokenSigner(testSecret)}).mintScopedLLMToken(llmClaims{
		User: uid, Node: n.id, Task: taskID, Secret: "k1", Exp: time.Now().Add(time.Hour).Unix()})

	// Invalid scope; scope bot without a run (legacy token, no task header).
	if code, m := post("/api/node/memory/add", scoped, nil, map[string]any{"text": "x", "scope": "everyone"}); code != 400 {
		t.Fatalf("bad scope: %d %v", code, m)
	}
	if code, m := post("/api/node/memory/add", lt, nil, map[string]any{"text": "I answer in bullet points", "scope": "bot"}); code != 400 || m["error"].(map[string]any)["code"] != "no_bot" {
		t.Fatalf("scope bot without a run: %d %v", code, m)
	}

	// The run's bot owns a private memory; a shared one is written next to it.
	code, m := post("/api/node/memory/add", scoped, nil, map[string]any{"text": "I answer in bullet points", "kind": "note", "scope": "bot"})
	if code != 201 {
		t.Fatalf("add bot memory: %d %v", code, m)
	}
	if code, m := post("/api/node/memory/add", scoped, nil, map[string]any{"text": "The user lives in Berlin", "kind": "fact"}); code != 201 {
		t.Fatalf("add shared memory: %d %v", code, m)
	}

	// Search from the run sees both and reports scope / bot_id.
	code, m = post("/api/node/memory/search", scoped, nil, map[string]any{"query": "bullet points Berlin"})
	if code != 200 {
		t.Fatalf("search: %d %v", code, m)
	}
	seen := map[string]string{}
	for _, h := range m["memories"].([]any) {
		hm := h.(map[string]any)
		seen[hm["text"].(string)], _ = hm["scope"].(string)
		if hm["scope"] == "bot" && hm["bot_id"] != bot.ID {
			t.Fatalf("bot memory carries bot_id %v, want %s", hm["bot_id"], bot.ID)
		}
	}
	if seen["I answer in bullet points"] != "bot" || seen["The user lives in Berlin"] != "shared" {
		t.Fatalf("search scopes = %v", seen)
	}

	// Without a run only shared memories are visible: a bot's private ones never leak.
	code, m = post("/api/node/memory/search", lt, nil, map[string]any{"query": "bullet points Berlin"})
	if code != 200 {
		t.Fatalf("search without run: %d %v", code, m)
	}
	for _, h := range m["memories"].([]any) {
		if h.(map[string]any)["scope"] != "shared" {
			t.Fatalf("private memory leaked to a call without a run: %v", h)
		}
	}

	// Web list filters.
	list := func(qs string) []map[string]any {
		t.Helper()
		code, um := e.do("GET", "/api/memory"+qs, tok, nil)
		if code != 200 {
			t.Fatalf("GET /api/memory%s: %d %v", qs, code, um)
		}
		var out []map[string]any
		for _, r := range um["memories"].([]any) {
			out = append(out, r.(map[string]any))
		}
		return out
	}
	if rows := list("?scope=bot&bot=" + bot.ID); len(rows) != 1 || rows[0]["scope"] != "bot" || rows[0]["bot_id"] != bot.ID {
		t.Fatalf("scope=bot: %v", rows)
	}
	if rows := list("?scope=shared"); len(rows) != 1 || rows[0]["scope"] != "shared" {
		t.Fatalf("scope=shared: %v", rows)
	}
	if code, _ := e.do("GET", "/api/memory?scope=nope", tok, nil); code != 400 {
		t.Fatalf("bad scope filter: %d", code)
	}

	// Web write: the bot must be the user's.
	if code, m := e.do("POST", "/api/memory", tok, map[string]any{"text": "Keep replies short", "scope": "bot"}); code != 400 {
		t.Fatalf("bot memory without bot_id: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/memory", tok, map[string]any{"text": "Keep replies short", "scope": "bot", "bot_id": "someone-elses"}); code != 400 {
		t.Fatalf("foreign bot: %d %v", code, m)
	}
	if code, m := e.do("POST", "/api/memory", tok, map[string]any{"text": "Keep replies short", "kind": "preference", "scope": "bot", "bot_id": bot.ID}); code != 201 {
		t.Fatalf("web bot memory: %d %v", code, m)
	}
	if rows := list("?scope=bot&bot=" + bot.ID); len(rows) != 2 {
		t.Fatalf("after web write: %v", rows)
	}
	if rows := list("?q=short"); len(rows) == 0 || rows[0]["source"] != "web" {
		t.Fatalf("web memory source: %v", rows)
	}
}

func TestNodeImportanceScale(t *testing.T) {
	for in, want := range map[float64]int{0: 0, -1: 0, 0.01: 1, 0.5: 3, 1: 5, 2: 2, 3.6: 4, 9: 5} {
		if got := nodeImportance(in); got != want {
			t.Errorf("nodeImportance(%v) = %d, want %d", in, got, want)
		}
	}
}
