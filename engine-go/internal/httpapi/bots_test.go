package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/wire"
)

type botHarness struct {
	t      *testing.T
	st     contracts.Store
	mu     sync.Mutex
	events []contracts.SyncEvent
	call   func(method, path, token string, body any) *httptest.ResponseRecorder
}

func newBotHarness(t *testing.T) *botHarness {
	t.Helper()
	raw, err := store.New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	b := &botHarness{t: t, st: raw}
	h := New(Deps{Store: b.st, TokenSecret: testSecret, Publish: func(_ string, e contracts.SyncEvent) {
		b.mu.Lock()
		b.events = append(b.events, e)
		b.mu.Unlock()
	}})
	b.call = func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	return b
}

func (b *botHarness) register(email string) string {
	b.t.Helper()
	rec := b.call("POST", "/api/register", "", map[string]any{"email": email, "password": "correct-horse", "name": "Ann"})
	if rec.Code != 201 {
		b.t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	return decode(b.t, rec)["token"].(string)
}

func (b *botHarness) must(want int, rec *httptest.ResponseRecorder, what string) map[string]any {
	b.t.Helper()
	if rec.Code != want {
		b.t.Fatalf("%s: status %d, want %d: %s", what, rec.Code, want, rec.Body.String())
	}
	if rec.Body.Len() == 0 {
		return nil
	}
	return decode(b.t, rec)
}

func (b *botHarness) wantErr(status int, code string, rec *httptest.ResponseRecorder, what string) {
	b.t.Helper()
	if rec.Code != status || errCode(b.t, rec) != code {
		b.t.Fatalf("%s: got %d %s, want %d %s", what, rec.Code, rec.Body.String(), status, code)
	}
}

func (b *botHarness) eventKinds(kind string) []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, e := range b.events {
		if e.Kind == kind {
			var m map[string]any
			_ = json.Unmarshal(e.Payload, &m)
			out = append(out, m)
		}
	}
	return out
}

func botsOf(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, x := range m["bots"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func TestBots_CRUDAndValidation(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("bots@example.com")
	other := b.register("other@example.com")

	// The list always holds the default bot.
	m := b.must(200, b.call("GET", "/api/bots", tok, nil), "list")
	bots := botsOf(m)
	if len(bots) != 1 || bots[0]["is_default"] != true {
		t.Fatalf("default bots = %v", bots)
	}
	def := bots[0]
	if _, ok := m["folders"].([]any); !ok {
		t.Fatalf("folders missing: %v", m)
	}

	// Validation.
	b.wantErr(400, "invalid_name", b.call("POST", "/api/bots", tok, map[string]any{"name": "  "}), "empty name")
	b.wantErr(400, "invalid_name", b.call("POST", "/api/bots", tok, map[string]any{"name": strings.Repeat("x", 41)}), "long name")
	b.wantErr(400, "invalid_label", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "label": strings.Repeat("l", 25)}), "label")
	b.wantErr(400, "invalid_instructions", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "instructions": strings.Repeat("i", 8001)}), "instructions")
	b.wantErr(400, "invalid_avatar", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "avatar": map[string]any{"shape": "star", "color": 1}}), "shape")
	b.wantErr(400, "invalid_avatar", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "avatar": map[string]any{"shape": "hex", "color": 11}}), "color")
	b.wantErr(400, "invalid_memory_policy", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "memory_policy": "public"}), "memory")
	b.wantErr(400, "invalid_node_id", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "node_id": "nope"}), "node")
	b.wantErr(400, "invalid_folder_id", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "folder_id": "nope"}), "folder")
	b.wantErr(400, "invalid_json", b.call("POST", "/api/bots", tok, map[string]any{"name": "A", "bogus": 1}), "unknown field")

	// Create.
	m = b.must(201, b.call("POST", "/api/bots", tok, map[string]any{
		"name": " Chief of Staff ", "label": "Ops", "instructions": "Run my week.",
		"avatar": map[string]any{"shape": "diamond", "color": 7}, "model": "gpt-x", "node_id": "cloud",
		"notify": false, "memory_policy": "private", "pinned": true,
	}), "create")
	bot := m["bot"].(map[string]any)
	if bot["name"] != "Chief of Staff" || bot["label"] != "Ops" || bot["is_default"] != false || bot["pinned"] != true ||
		bot["notify"] != false || bot["memory_policy"] != "private" || bot["node_id"] != "cloud" || bot["model"] != "gpt-x" {
		t.Fatalf("created = %v", bot)
	}
	if av := bot["avatar"].(map[string]any); av["shape"] != "diamond" || av["color"].(float64) != 7 {
		t.Fatalf("avatar = %v", av)
	}
	if bot["handle"] == "" || bot["dm_thread_id"] != nil || bot["folder_id"] != nil || bot["archived_at"] != nil {
		t.Fatalf("defaults = %v", bot)
	}
	id := bot["id"].(string)

	// Get / owner scoping.
	b.must(200, b.call("GET", "/api/bots/"+id, tok, nil), "get")
	b.wantErr(404, "not_found", b.call("GET", "/api/bots/"+id, other, nil), "other user get")
	b.wantErr(404, "not_found", b.call("PATCH", "/api/bots/"+id, other, map[string]any{"name": "x"}), "other user patch")

	// Patch.
	m = b.must(200, b.call("PATCH", "/api/bots/"+id, tok, map[string]any{
		"name": "CoS", "hidden": true, "sort": 3, "avatar": map[string]any{"shape": "ring", "color": 2},
	}), "patch")
	bot = m["bot"].(map[string]any)
	if bot["name"] != "CoS" || bot["hidden"] != true || bot["sort"].(float64) != 3 || bot["label"] != "Ops" {
		t.Fatalf("patched = %v", bot)
	}
	b.wantErr(400, "invalid_name", b.call("PATCH", "/api/bots/"+id, tok, map[string]any{"name": ""}), "patch empty name")

	// Folders.
	b.wantErr(400, "invalid_name", b.call("POST", "/api/bot-folders", tok, map[string]any{}), "folder no name")
	m = b.must(201, b.call("POST", "/api/bot-folders", tok, map[string]any{"name": "Work"}), "folder create")
	fid := m["folder"].(map[string]any)["id"].(string)
	m = b.must(200, b.call("PATCH", "/api/bot-folders/"+fid, tok, map[string]any{"collapsed": true, "name": "Job"}), "folder patch")
	if f := m["folder"].(map[string]any); f["name"] != "Job" || f["collapsed"] != true {
		t.Fatalf("folder = %v", f)
	}
	b.wantErr(404, "not_found", b.call("PATCH", "/api/bot-folders/"+fid, other, map[string]any{"name": "x"}), "other folder patch")
	m = b.must(200, b.call("PATCH", "/api/bots/"+id, tok, map[string]any{"folder_id": fid}), "into folder")
	if m["bot"].(map[string]any)["folder_id"] != fid {
		t.Fatalf("folder_id = %v", m)
	}
	if fs := b.must(200, b.call("GET", "/api/bot-folders", tok, nil), "folders")["folders"].([]any); len(fs) != 1 {
		t.Fatalf("folders = %v", fs)
	}
	b.wantErr(404, "not_found", b.call("DELETE", "/api/bot-folders/"+fid, other, nil), "other folder delete")
	b.must(204, b.call("DELETE", "/api/bot-folders/"+fid, tok, nil), "folder delete")
	if m := b.must(200, b.call("GET", "/api/bots/"+id, tok, nil), "after folder delete"); m["bot"].(map[string]any)["folder_id"] != nil {
		t.Fatalf("bot still in deleted folder: %v", m)
	}

	// Events.
	ups := b.eventKinds(kindBotUpdate)
	if len(ups) < 3 {
		t.Fatalf("bot_update events = %d", len(ups))
	}
	if last := ups[len(ups)-1]; last["id"] != id || last["folder_id"] != nil {
		t.Fatalf("last bot_update = %v", last)
	}
	fev := b.eventKinds(kindBotFolderUpdate)
	if len(fev) != 3 || fev[2]["deleted"] != true {
		t.Fatalf("bot_folder_update events = %v", fev)
	}
	_ = def
}

func TestBots_ArchiveRules(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("arch@example.com")
	def := botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "list"))[0]
	defID := def["id"].(string)

	b.wantErr(409, "default_bot", b.call("DELETE", "/api/bots/"+defID, tok, nil), "archive default")
	b.wantErr(409, "default_bot", b.call("PATCH", "/api/bots/"+defID, tok, map[string]any{"archived": true}), "patch-archive default")

	id := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": "Temp"}), "create")["bot"].(map[string]any)["id"].(string)
	b.must(204, b.call("DELETE", "/api/bots/"+id, tok, nil), "archive")
	b.must(204, b.call("DELETE", "/api/bots/"+id, tok, nil), "archive again is a no-op")
	if bots := botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "list")); len(bots) != 1 {
		t.Fatalf("archived bot still listed: %v", bots)
	}
	all := botsOf(b.must(200, b.call("GET", "/api/bots?archived=1", tok, nil), "list archived"))
	if len(all) != 2 {
		t.Fatalf("archived list = %v", all)
	}
	// An archived bot gets no new threads; unarchive restores it.
	b.wantErr(409, "bot_archived", b.call("POST", "/api/threads", tok, map[string]any{"bot_id": id}), "thread on archived bot")
	b.wantErr(409, "bot_archived", b.call("POST", "/api/bots/"+id+"/dm", tok, nil), "dm on archived bot")
	m := b.must(200, b.call("PATCH", "/api/bots/"+id, tok, map[string]any{"archived": false}), "unarchive")
	if m["bot"].(map[string]any)["archived_at"] != nil {
		t.Fatalf("still archived: %v", m)
	}

	// The last non-archived bot cannot be archived (here: the default is
	// archived behind the API's back, leaving one live bot).
	bs := b.st.(contracts.BotStore)
	uid := userOfTok(t, b, tok)
	yes := true
	if _, err := bs.UpdateBot(context.Background(), uid, defID, contracts.BotPatch{Archived: &yes}); err != nil {
		t.Fatal(err)
	}
	b.wantErr(409, "last_bot", b.call("DELETE", "/api/bots/"+id, tok, nil), "archive last bot")
	if len(b.eventKinds(kindBotUpdate)) < 3 {
		t.Fatal("archive did not emit bot_update")
	}
}

func userOfTok(t *testing.T, b *botHarness, tok string) string {
	t.Helper()
	return b.must(200, b.call("GET", "/api/me", tok, nil), "me")["user"].(map[string]any)["id"].(string)
}

func TestBots_DMAndThreads(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("dm@example.com")
	other := b.register("dm2@example.com")
	def := botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "list"))[0]
	defID := def["id"].(string)
	m := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": "Researcher", "node_id": "cloud"}), "create")
	id := m["bot"].(map[string]any)["id"].(string)

	// DM: lazy, idempotent.
	m = b.must(200, b.call("POST", "/api/bots/"+id+"/dm", tok, nil), "dm")
	dm := m["thread"].(map[string]any)
	if m["created"] != true || dm["bot_id"] != id || dm["kind"] != "dm" || dm["title"] != "Researcher" || dm["node_id"] != "cloud" {
		t.Fatalf("dm = %v", m)
	}
	m = b.must(200, b.call("POST", "/api/bots/"+id+"/dm", tok, nil), "dm again")
	if m["created"] != false || m["thread"].(map[string]any)["id"] != dm["id"] {
		t.Fatalf("dm not idempotent: %v", m)
	}
	if got := b.must(200, b.call("GET", "/api/bots/"+id, tok, nil), "get")["bot"].(map[string]any)["dm_thread_id"]; got != dm["id"] {
		t.Fatalf("dm_thread_id = %v", got)
	}
	b.wantErr(404, "not_found", b.call("POST", "/api/bots/"+id+"/dm", other, nil), "other user dm")

	// Threads: with bot_id, without (default bot), foreign bot refused.
	m = b.must(201, b.call("POST", "/api/threads", tok, map[string]any{"title": "Topic A", "bot_id": id}), "topic")
	topic := m["thread"].(map[string]any)
	if topic["bot_id"] != id || topic["kind"] != "topic" || topic["node_id"] != "cloud" {
		t.Fatalf("topic = %v", topic)
	}
	m = b.must(201, b.call("POST", "/api/threads", tok, map[string]any{"title": "Plain"}), "plain")
	plain := m["thread"].(map[string]any)
	if plain["bot_id"] != defID {
		t.Fatalf("plain thread bot = %v, want default %s", plain["bot_id"], defID)
	}
	otherBot := botsOf(b.must(200, b.call("GET", "/api/bots", other, nil), "other list"))[0]["id"].(string)
	b.wantErr(400, "invalid_bot_id", b.call("POST", "/api/threads", tok, map[string]any{"bot_id": otherBot}), "foreign bot")

	// Listing by bot: dm first, then topics; another user's bot is 404.
	m = b.must(200, b.call("GET", "/api/bots/"+id+"/threads", tok, nil), "bot threads")
	ts := m["threads"].([]any)
	if len(ts) != 2 || ts[0].(map[string]any)["id"] != dm["id"] || ts[1].(map[string]any)["id"] != topic["id"] {
		t.Fatalf("bot threads = %v", ts)
	}
	m = b.must(200, b.call("GET", "/api/threads?bot="+defID, tok, nil), "threads?bot")
	ts = m["threads"].([]any)
	if len(ts) != 1 || ts[0].(map[string]any)["id"] != plain["id"] {
		t.Fatalf("threads?bot=default = %v", ts)
	}
	b.wantErr(404, "not_found", b.call("GET", "/api/threads?bot="+otherBot, tok, nil), "threads?bot foreign")
	m = b.must(200, b.call("GET", "/api/threads", tok, nil), "all threads")
	for _, x := range m["threads"].([]any) {
		th := x.(map[string]any)
		if th["bot_id"] == "" || th["kind"] == "" {
			t.Fatalf("thread without bot/kind: %v", th)
		}
		if _, ok := th["last_preview"]; !ok {
			t.Fatalf("thread without last_preview: %v", th)
		}
	}
	if len(m["threads"].([]any)) != 3 {
		t.Fatalf("all threads = %v", m)
	}
}

func TestBots_AgentCompatAndMe(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("agent@example.com")

	m := b.must(200, b.call("GET", "/api/me", tok, nil), "me")
	if m["bots_enabled"] != true {
		t.Fatalf("bots_enabled = %v", m["bots_enabled"])
	}

	b.must(200, b.call("PUT", "/api/agent", tok, map[string]any{"name": "Jarvis", "avatar": map[string]any{"shape": "blob", "color": "#22C55E"}}), "put agent")
	m = b.must(200, b.call("GET", "/api/agent", tok, nil), "get agent")
	av := m["avatar"].(map[string]any)
	if m["name"] != "Jarvis" || av["shape"] != "blob" || av["color"] != "#22c55e" {
		t.Fatalf("agent = %v", m)
	}
	def := botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "list"))[0]
	if def["name"] != "Jarvis" || def["avatar"].(map[string]any)["color"].(float64) != 4 || def["avatar"].(map[string]any)["shape"] != "blob" {
		t.Fatalf("default bot not in step with PUT /api/agent: %v", def)
	}

	// A new-only shape maps to orb; a palette colour maps to its hex.
	b.must(200, b.call("PATCH", "/api/bots/"+def["id"].(string), tok, map[string]any{"name": "J2", "avatar": map[string]any{"shape": "petal", "color": 8}}), "patch default")
	m = b.must(200, b.call("GET", "/api/agent", tok, nil), "get agent 2")
	av = m["avatar"].(map[string]any)
	if m["name"] != "J2" || av["shape"] != "orb" || av["color"] != "#ec4899" {
		t.Fatalf("agent compat view = %v", m)
	}
	// PUT without avatar keeps the bot's look.
	b.must(200, b.call("PUT", "/api/agent", tok, map[string]any{"name": "J3"}), "put name only")
	def = botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "list"))[0]
	if def["name"] != "J3" || def["avatar"].(map[string]any)["shape"] != "petal" {
		t.Fatalf("PUT name-only changed the look: %v", def)
	}
}

func TestPaletteMapping(t *testing.T) {
	for i := 1; i <= 10; i++ {
		if got := paletteIndex(botPaletteHex[i]); got != i {
			t.Errorf("paletteIndex(%s) = %d, want %d", botPaletteHex[i], got, i)
		}
	}
	if paletteIndex("bad") != 6 {
		t.Error("bad hex should map to 6")
	}
	if v := legacyAvatar(contracts.BotAvatar{Shape: "hex", Color: 1}); v.Shape != "orb" || v.Color != "#f97316" {
		t.Errorf("legacy = %v", v)
	}
	if v := legacyAvatar(contracts.BotAvatar{Shape: "square", Color: 1, LegacyColor: "#123456"}); v.Shape != "square" || v.Color != "#123456" {
		t.Errorf("legacy keeps hex = %v", v)
	}
}

func TestBots_501WithoutBotStore(t *testing.T) {
	hs := newHarness() // fakeStore: no BotStore
	if rec := hs.do("GET", "/api/bots", "u1", nil); rec.Code != 501 || errCode(t, rec) != "not_implemented" {
		t.Fatalf("GET /api/bots = %d %s", rec.Code, rec.Body.String())
	}
}

// The chat path stamps the user message and the task with the thread's bot.
func TestPostMessage_StampsBot(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("stamp@example.com")
	node, join := e.joinNode(tok, "box")
	node.mustRegister(join)
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{
		"kind": "model", "label": "OpenAI", "meta": map[string]any{"provider": "openai", "default_model": "gpt-test"},
		"sealed": map[string]string{node.id: node.seal("sk-test-key-123456")},
	})
	e.expectStatus(201, "", code, m, "create secret")
	node.connect()
	eventually(t, "node online", func() bool { return nodeStatusOf(e, tok, node.id) == "online" })
	pf := node.expect(wire.FramePushSecret)
	node.expect(wire.FramePushConfig)
	node.ack(pf, true, "")

	code, m = e.do("POST", "/api/bots", tok, map[string]any{"name": "Writer"})
	e.expectStatus(201, "", code, m, "bot")
	botID := m["bot"].(map[string]any)["id"].(string)
	code, m = e.do("POST", "/api/threads", tok, map[string]any{"title": "T", "node_id": node.id, "bot_id": botID})
	e.expectStatus(201, "", code, m, "thread")
	threadID := m["thread"].(map[string]any)["id"].(string)

	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tok, map[string]any{"content": "hello"})
	e.expectStatus(202, "", code, m, "post")
	node.expect(wire.FrameRun)
	taskID := m["task"].(map[string]any)["id"].(string)
	code, me := e.do("GET", "/api/me", tok, nil)
	e.expectStatus(200, "", code, me, "me")
	uid := me["user"].(map[string]any)["id"].(string)
	task, err := e.st.GetTask(context.Background(), uid, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.BotID != botID || task.Origin != contracts.OriginUser {
		t.Fatalf("task bot/origin = %q/%q, want %q/user", task.BotID, task.Origin, botID)
	}
	code, m = e.do("GET", "/api/threads/"+threadID+"/messages", tok, nil)
	e.expectStatus(200, "", code, m, "messages")
	msgs := m["messages"].([]any)
	if len(msgs) == 0 || msgs[0].(map[string]any)["author_kind"] != "user" {
		t.Fatalf("messages = %v", msgs)
	}
}

func TestBots_MakeMainBot(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("main@example.com")
	other := b.register("main2@example.com")
	uid := userOfTok(t, b, tok)
	oldID := botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "list"))[0]["id"].(string)
	newID := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": "Researcher"}), "create")["bot"].(map[string]any)["id"].(string)
	foreign := b.must(201, b.call("POST", "/api/bots", other, map[string]any{"name": "Theirs"}), "create other")["bot"].(map[string]any)["id"].(string)

	// A legacy chat with no bot_id belongs to the (old) default bot.
	legacy, err := b.st.CreateThread(context.Background(), uid, contracts.Thread{Title: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.BotID != "" {
		t.Fatalf("fixture thread has bot_id %q", legacy.BotID)
	}
	ownedBy := func(botID string) bool {
		m := b.must(200, b.call("GET", "/api/bots/"+botID+"/threads", tok, nil), "bot threads")
		for _, x := range m["threads"].([]any) {
			if x.(map[string]any)["id"] == legacy.ID {
				return true
			}
		}
		return false
	}
	if !ownedBy(oldID) || ownedBy(newID) {
		t.Fatal("legacy thread should start with the default bot")
	}

	// Foreign bot: not found. Own bot: switches.
	b.wantErr(404, "not_found", b.call("PUT", "/api/bots/"+foreign+"/default", tok, nil), "foreign bot")
	m := b.must(200, b.call("PUT", "/api/bots/"+newID+"/default", tok, nil), "make main")
	if m["bot"].(map[string]any)["is_default"] != true {
		t.Fatalf("not default: %v", m)
	}
	defaults := 0
	for _, x := range botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "list")) {
		if x["is_default"] == true {
			defaults++
			if x["id"] != newID {
				t.Fatalf("wrong default: %v", x)
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("defaults = %d", defaults)
	}
	// The legacy chat stayed with the old bot.
	if !ownedBy(oldID) || ownedBy(newID) {
		t.Fatal("legacy thread moved to the new main bot")
	}
	got, err := b.st.GetThread(context.Background(), uid, legacy.ID)
	if err != nil || got.BotID != oldID {
		t.Fatalf("thread bot_id = %q (%v), want %q", got.BotID, err, oldID)
	}
	// Repeat is a no-op.
	b.must(200, b.call("PUT", "/api/bots/"+newID+"/default", tok, nil), "make main again")
	// The legacy agent view follows the main bot.
	if a := b.must(200, b.call("GET", "/api/agent", tok, nil), "agent"); a["name"] != "Researcher" && a["agent"] == nil {
		t.Fatalf("agent view: %v", a)
	}

	// An archived bot cannot become main.
	yes := true
	third := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": "Old"}), "create third")["bot"].(map[string]any)["id"].(string)
	if _, err := b.st.(contracts.BotStore).UpdateBot(context.Background(), uid, third, contracts.BotPatch{Archived: &yes}); err != nil {
		t.Fatal(err)
	}
	b.wantErr(409, "bot_archived", b.call("PUT", "/api/bots/"+third+"/default", tok, nil), "archived")
}
