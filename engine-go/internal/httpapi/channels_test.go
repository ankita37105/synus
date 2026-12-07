package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func chans(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, x := range m["channels"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func memberHandles(ch map[string]any) string {
	var hs []string
	for _, x := range ch["members"].([]any) {
		m := x.(map[string]any)
		h := m["handle"].(string)
		if m["lead"] == true {
			h += "*"
		}
		hs = append(hs, h)
	}
	return strings.Join(hs, ",")
}

func TestChannels_RESTLifecycle(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("chan@example.com")
	other := b.register("chan2@example.com")
	mk := func(tok, name string) string {
		m := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": name}), "create bot "+name)
		return m["bot"].(map[string]any)["id"].(string)
	}
	ada, bo, cy := mk(tok, "Ada"), mk(tok, "Bo"), mk(tok, "Cy")
	foreign := mk(other, "Zed")

	b.wantErr(400, "invalid_bot_ids", b.call("POST", "/api/channels", tok, map[string]any{"name": "x", "bot_ids": []string{}}), "no bots")
	b.wantErr(400, "invalid_bot_id", b.call("POST", "/api/channels", tok, map[string]any{"name": "x", "bot_ids": []string{foreign}}), "foreign bot")
	b.wantErr(400, "invalid_lead", b.call("POST", "/api/channels", tok, map[string]any{"name": "x", "bot_ids": []string{ada}, "lead_bot_id": bo}), "lead outside")
	b.wantErr(400, "invalid_name", b.call("POST", "/api/channels", tok, map[string]any{"name": strings.Repeat("n", 61), "bot_ids": []string{ada}}), "long name")

	m := b.must(201, b.call("POST", "/api/channels", tok, map[string]any{"name": "Launch crew", "bot_ids": []string{ada, bo}, "lead_bot_id": bo}), "create")
	ch := m["channel"].(map[string]any)
	id := ch["id"].(string)
	if ch["name"] != "Launch crew" || ch["lead_bot_id"] != bo || memberHandles(ch) != "bo*,ada" {
		t.Fatalf("channel = %v", ch)
	}
	first := ch["members"].([]any)[0].(map[string]any)
	if first["avatar"].(map[string]any)["shape"] == "" || first["joined_at"].(float64) == 0 || first["name"] != "Bo" {
		t.Fatalf("member view = %v", first)
	}
	// The thread is a channel thread led by Bo, hidden from the bots' own thread lists.
	th := b.must(200, b.call("GET", "/api/threads", tok, nil), "threads")
	var kind, bot string
	for _, x := range th["threads"].([]any) {
		tv := x.(map[string]any)
		if tv["id"] == id {
			kind, bot = tv["kind"].(string), tv["bot_id"].(string)
		}
	}
	if kind != "channel" || bot != bo {
		t.Fatalf("thread kind=%q bot=%q", kind, bot)
	}
	bt := b.must(200, b.call("GET", "/api/bots/"+bo+"/threads", tok, nil), "bot threads")
	for _, x := range bt["threads"].([]any) {
		if x.(map[string]any)["id"] == id {
			t.Fatal("a channel is listed under its lead's own threads")
		}
	}
	// A name is derived when none is given.
	m = b.must(201, b.call("POST", "/api/channels", tok, map[string]any{"bot_ids": []string{cy, ada}}), "create unnamed")
	if m["channel"].(map[string]any)["name"] != "Cy, Ada" || m["channel"].(map[string]any)["lead_bot_id"] != cy {
		t.Fatalf("unnamed = %v", m["channel"])
	}

	list := chans(b.must(200, b.call("GET", "/api/channels", tok, nil), "list"))
	if len(list) != 2 || len(chans(b.must(200, b.call("GET", "/api/channels", other, nil), "other list"))) != 0 {
		t.Fatalf("list = %v", list)
	}
	b.wantErr(404, "not_found", b.call("GET", "/api/channels/"+id, other, nil), "foreign get")
	b.wantErr(404, "not_found", b.call("GET", "/api/channels/nope", tok, nil), "unknown get")

	m = b.must(200, b.call("PATCH", "/api/channels/"+id, tok, map[string]any{"name": "  Renamed "}), "rename")
	if m["channel"].(map[string]any)["name"] != "Renamed" {
		t.Fatalf("rename = %v", m)
	}
	b.wantErr(400, "invalid_name", b.call("PATCH", "/api/channels/"+id, tok, map[string]any{"name": " "}), "empty rename")

	m = b.must(200, b.call("POST", "/api/channels/"+id+"/members", tok, map[string]any{"bot_id": cy}), "add")
	if memberHandles(m["channel"].(map[string]any)) != "bo*,ada,cy" {
		t.Fatalf("after add = %v", memberHandles(m["channel"].(map[string]any)))
	}
	b.must(200, b.call("POST", "/api/channels/"+id+"/members", tok, map[string]any{"bot_id": cy}), "add again")
	b.wantErr(400, "invalid_bot_id", b.call("POST", "/api/channels/"+id+"/members", tok, map[string]any{"bot_id": foreign}), "add foreign")
	m = b.must(200, b.call("PUT", "/api/channels/"+id+"/lead", tok, map[string]any{"bot_id": cy}), "lead")
	if memberHandles(m["channel"].(map[string]any)) != "cy*,bo,ada" || m["channel"].(map[string]any)["lead_bot_id"] != cy {
		t.Fatalf("after lead = %v", m)
	}
	b.wantErr(404, "not_found", b.call("PUT", "/api/channels/"+id+"/lead", tok, map[string]any{"bot_id": foreign}), "lead of a non-member")
	if g, _ := b.st.GetThread(context.Background(), userIDOfStr(t, b, tok), id); g.BotID != cy {
		t.Fatalf("thread bot = %q, want the lead %q", g.BotID, cy)
	}
	m = b.must(200, b.call("DELETE", "/api/channels/"+id+"/members/"+cy, tok, nil), "remove lead")
	if memberHandles(m["channel"].(map[string]any)) != "bo*,ada" {
		t.Fatalf("after removing the lead = %v", memberHandles(m["channel"].(map[string]any)))
	}
	b.wantErr(404, "not_found", b.call("DELETE", "/api/channels/"+id+"/members/"+cy, tok, nil), "remove twice")
	b.must(200, b.call("DELETE", "/api/channels/"+id+"/members/"+ada, tok, nil), "remove ada")
	b.wantErr(409, "last_member", b.call("DELETE", "/api/channels/"+id+"/members/"+bo, tok, nil), "remove the last")

	var ids []string
	for i := 0; i < 6; i++ {
		ids = append(ids, mk(tok, "Cap"+string(rune('A'+i))))
	}
	m = b.must(201, b.call("POST", "/api/channels", tok, map[string]any{"name": "full", "bot_ids": ids}), "create full")
	fid := m["channel"].(map[string]any)["id"].(string)
	b.wantErr(409, "channel_full", b.call("POST", "/api/channels/"+fid+"/members", tok, map[string]any{"bot_id": ada}), "7th member")
	b.wantErr(409, "channel_full", b.call("POST", "/api/channels", tok, map[string]any{"name": "toobig", "bot_ids": append(ids, ada)}), "7 at creation")

	tid := b.must(201, b.call("POST", "/api/threads", tok, map[string]any{"title": "t"}), "thread")["thread"].(map[string]any)["id"].(string)
	b.wantErr(404, "not_found", b.call("GET", "/api/channels/"+tid, tok, nil), "topic thread as channel")
	b.wantErr(404, "not_found", b.call("GET", "/api/bot-links/nope/exchange", tok, nil), "exchange")
}

func userIDOfStr(t *testing.T, b *botHarness, tok string) string {
	t.Helper()
	m := b.must(200, b.call("GET", "/api/me", tok, nil), "me")
	if u, ok := m["user"].(map[string]any); ok {
		return u["id"].(string)
	}
	return m["id"].(string)
}

func TestAddressedBots(t *testing.T) {
	members := []contracts.ChannelMember{{BotID: "1", IsLead: true}, {BotID: "2"}, {BotID: "3"}}
	handles := map[string]string{"1": "lead-bot", "2": "eng", "3": "design"}
	cases := []struct {
		text string
		want string
	}{
		{"hello everyone", "1"},
		{"@eng can you look", "2"},
		{"@design and @eng please", "3,2"},
		{"@ENG shout", "2"},
		{"@eng @eng again", "2"},
		{"mail me at x@eng.com", "1"},
		{"@nobody hi", "1"},
		{"hi @lead-bot, and @design.", "1,3"},
		{"(@eng)", "2"},
		{"@everyone standup please", "1,2,3"},
		{"@design first, then @all", "3,1,2"},
		{"@ALL hi", "1,2,3"},
		{"mail team@everyone.com", "1"},
	}
	for _, c := range cases {
		got := strings.Join(addressedBots(c.text, members, handles), ",")
		if got != c.want {
			t.Errorf("addressedBots(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

func TestAddressedBots_MemberNamedEveryoneWins(t *testing.T) {
	members := []contracts.ChannelMember{{BotID: "1", IsLead: true}, {BotID: "2"}}
	handles := map[string]string{"1": "lead", "2": "everyone"}
	if got := strings.Join(addressedBots("@everyone hi", members, handles), ","); got != "2" {
		t.Fatalf("got %q, want the bot whose handle is everyone", got)
	}
}

// ---- end to end with a connected server ----

type chanEnv struct {
	*llmEnv
	tok, uid string
	node     *fakeNode
	alice    string
	bob      string
}

func newChanEnv(t *testing.T) *chanEnv {
	t.Helper()
	e := newLLMEnv(t, nil)
	c := &chanEnv{llmEnv: e}
	c.tok = e.user("chan-e2e@example.com")
	c.uid = userIDOf(t, e.e2e, c.tok)
	c.node, _ = e.readyNode(c.tok, "alpha", 5)
	mk := func(name string) string {
		code, m := e.do("POST", "/api/bots", c.tok, map[string]any{"name": name})
		e.expectStatus(201, "", code, m, "create "+name)
		return m["bot"].(map[string]any)["id"].(string)
	}
	c.alice, c.bob = mk("Alice"), mk("Bob")
	return c
}

// runningTask starts a chat with bot (ack'd, so running) and returns its task id
// and a scoped run token for it.
func (c *chanEnv) runningTask(t *testing.T, bot string) (string, string) {
	t.Helper()
	th := c.newThread(c.tok, map[string]any{"title": "work", "bot_id": bot})
	task := c.say(c.tok, th, map[string]any{"content": "work on it", "node_id": c.node.id})
	id := task["id"].(string)
	c.node.ack(c.node.expect(wire.FrameRun), true, "")
	eventually(t, "task running", func() bool {
		tk, err := c.st.GetTask(context.Background(), c.uid, id)
		return err == nil && tk.Status == contracts.TaskRunning
	})
	tok := (&server{signer: newTokenSigner(testSecret)}).mintScopedLLMToken(llmClaims{
		User: c.uid, Node: c.node.id, Task: id, Secret: "k1", Exp: time.Now().Add(time.Hour).Unix()})
	return id, tok
}

func (c *chanEnv) post(path, token string, body any) (int, map[string]any) {
	b, _ := json.Marshal(body)
	code, raw := c.call("POST", path, token, nil, string(b))
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	return code, m
}

func TestNodeBotRoutes(t *testing.T) {
	c := newChanEnv(t)
	taskID, run := c.runningTask(t, c.alice)

	if code, _ := c.post("/api/node/bots/message", "", map[string]any{"to": "bob", "text": "hi"}); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := c.post("/api/node/bots/message", c.node.token, map[string]any{"to": "bob", "text": "hi"}); code != 401 {
		t.Fatalf("the node token must not work: %d", code)
	}
	if code, _ := c.post("/api/node/bots/message", run+"x", map[string]any{"to": "bob", "text": "hi"}); code != 401 {
		t.Fatalf("tampered token: %d", code)
	}

	code, raw := c.call("GET", "/api/node/bots/list", run, nil, "")
	var lst struct {
		Bots []contracts.BotInfo `json:"bots"`
	}
	if code != 200 || json.Unmarshal([]byte(raw), &lst) != nil {
		t.Fatalf("list: %d %s", code, raw)
	}
	self, other := 0, 0
	for _, b := range lst.Bots {
		if b.Self {
			self++
			if b.Handle != "alice" {
				t.Fatalf("self is %+v, want alice (the task's bot)", b)
			}
		}
		if b.Handle == "bob" {
			other++
		}
	}
	if self != 1 || other != 1 {
		t.Fatalf("list = %+v", lst.Bots)
	}

	for _, tc := range []struct {
		body map[string]any
		code int
		want string
	}{
		{map[string]any{"to": "alice", "text": "me"}, 400, "self_message"},
		{map[string]any{"to": "ghost", "text": "x"}, 404, "bot_not_found"},
		{map[string]any{"to": "bob", "text": " "}, 400, "invalid_request"},
	} {
		code, m := c.post("/api/node/bots/message", run, tc.body)
		if code != tc.code || m["ok"] != false || m["code"] != tc.want || m["error"] == "" {
			t.Fatalf("%v -> %d %v", tc.body, code, m)
		}
	}
	// The sender is the task's bot, whatever the body says.
	code, m := c.post("/api/node/bots/message", run, map[string]any{"to": "bob", "text": "ping", "from": c.bob, "request_id": "r1"})
	if code != 200 || m["ok"] != true || m["status"] != "sent" || m["link_id"] == "" || m["task_id"] == "" {
		t.Fatalf("message: %d %v", code, m)
	}
	bobRun := c.node.expect(wire.FrameRun)
	var rd wire.RunData
	if err := json.Unmarshal(bobRun.Data, &rd); err != nil || rd.TaskID != m["task_id"] {
		t.Fatalf("bob's run = %s", bobRun.Data)
	}
	ms := c.st.(contracts.BotMsgStore)
	l, err := ms.GetBotLink(context.Background(), c.uid, m["link_id"].(string))
	if err != nil || l.FromBotID != c.alice || l.ToBotID != c.bob || l.FromTaskID != taskID || !l.ExpectReply || l.Text != "ping" {
		t.Fatalf("link = %+v %v", l, err)
	}
	code, m2 := c.post("/api/node/bots/message", run, map[string]any{"to": "bob", "text": "ping", "request_id": "r1"})
	if code != 200 || m2["status"] != "duplicate" || m2["link_id"] != m["link_id"] {
		t.Fatalf("duplicate: %d %v", code, m2)
	}
	c.node.quiet(300*time.Millisecond, wire.FrameRun)
	code, m3 := c.post("/api/node/bots/message", run, map[string]any{"to": "@bob", "text": "fyi", "expect_reply": false})
	if code != 200 {
		t.Fatalf("no-reply message: %d %v", code, m3)
	}
	if l, _ := ms.GetBotLink(context.Background(), c.uid, m3["link_id"].(string)); l.ExpectReply {
		t.Fatal("expect_reply=false was stored as true")
	}

	done := contracts.TaskDone
	now := time.Now().UTC()
	if _, err := c.st.UpdateTask(context.Background(), c.uid, taskID, contracts.TaskPatch{Status: &done, FinishedAt: &now}); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.post("/api/node/bots/message", run, map[string]any{"to": "bob", "text": "late"}); code != 403 {
		t.Fatalf("finished task: %d", code)
	}
}

func TestChannelMessageRouting(t *testing.T) {
	c := newChanEnv(t)
	code, m := c.do("POST", "/api/channels", c.tok, map[string]any{"name": "crew", "bot_ids": []string{c.alice, c.bob}, "lead_bot_id": c.alice})
	c.expectStatus(201, "", code, m, "create channel")
	id := m["channel"].(map[string]any)["id"].(string)

	post := func(content string) map[string]any {
		t.Helper()
		code, m := c.do("POST", "/api/threads/"+id+"/messages", c.tok, map[string]any{"content": content, "node_id": c.node.id})
		c.expectStatus(202, "", code, m, "post "+content)
		return m
	}
	botsOf := func(m map[string]any) []string {
		var out []string
		for _, x := range m["tasks"].([]any) {
			out = append(out, x.(map[string]any)["bot_id"].(string))
		}
		return out
	}

	m = post("what is the plan?")
	if got := botsOf(m); len(got) != 1 || got[0] != c.alice {
		t.Fatalf("no mention -> %v, want the lead", got)
	}
	f := c.node.expect(wire.FrameRun)
	var rd wire.RunData
	if err := json.Unmarshal(f.Data, &rd); err != nil || rd.ThreadID != id {
		t.Fatalf("run = %s", f.Data)
	}
	c.node.ack(f, true, "")
	first := m["task"].(map[string]any)["id"].(string)
	done := contracts.TaskDone
	now := time.Now().UTC()
	if _, err := c.st.UpdateTask(context.Background(), c.uid, first, contracts.TaskPatch{Status: &done, FinishedAt: &now}); err != nil {
		t.Fatal(err)
	}

	m = post("@bob and @alice, review please")
	got := botsOf(m)
	if len(got) != 2 || got[0] == got[1] || got[0] != c.bob {
		t.Fatalf("both mentioned -> %v", got)
	}
	c.node.ack(c.node.expect(wire.FrameRun), true, "")
	c.node.ack(c.node.expect(wire.FrameRun), true, "")
	msgs, _ := c.st.ListMessages(context.Background(), c.uid, id)
	users := 0
	for _, x := range msgs {
		if x.Role == "user" && x.Content == "@bob and @alice, review please" {
			users++
		}
	}
	if users != 1 {
		t.Fatalf("the user's message was saved %d times", users)
	}
	for _, tk := range m["tasks"].([]any) {
		tid := tk.(map[string]any)["id"].(string)
		got, _ := c.st.GetTask(context.Background(), c.uid, tid)
		if got.BotID == "" || got.Origin != contracts.OriginUser || got.ThreadID != id {
			t.Fatalf("task = %+v", got)
		}
	}
}

func TestPickResponder(t *testing.T) {
	members := []contracts.ChannelMember{{BotID: "1", IsLead: true}, {BotID: "2"}, {BotID: "3"}}
	bots := map[string]contracts.Bot{
		"1": {ID: "1", Name: "Chief", Handle: "chief", Label: "Lead", Instructions: "Coordinate the team and answer general questions."},
		"2": {ID: "2", Name: "Pip", Handle: "pip", Label: "Engineering", Instructions: "Fix bugs, review code, write tests for the backend."},
		"3": {ID: "3", Name: "Dot", Handle: "dot", Label: "Design", Instructions: "Design mockups, colors and layouts."},
	}
	cases := []struct {
		text, want, reason string
	}{
		{"can you fix the engineering bugs in this code", "2", "Engineering role"},
		{"please review the design layouts", "3", "Design role"},
		{"good morning", "1", ""},
		{"", "1", ""},
		{"the and for", "1", ""},
	}
	for _, c := range cases {
		id, picked, why := pickResponder(c.text, members, bots, "")
		if id != c.want || why != c.reason || picked != (c.want != "1") {
			t.Errorf("pickResponder(%q) = %q,%v,%q want %q,%q", c.text, id, picked, why, c.want, c.reason)
		}
	}
	// two members match: only the higher score (one bot) is picked
	if id, _, _ := pickResponder("engineering design", members, bots, ""); id != "3" {
		t.Errorf("two matches = %q, want the higher scorer 3", id)
	}
	// the lead wins when it fits as well
	bots["1"] = contracts.Bot{ID: "1", Name: "Chief", Handle: "chief", Instructions: "Fix bugs and review code."}
	if id, _, _ := pickResponder("fix bugs and review code", members, bots, ""); id != "1" {
		t.Errorf("lead fits equally, got %q", id)
	}
	// single member: always the lead
	if id, picked, _ := pickResponder("fix bugs", members[:1], bots, ""); id != "1" || picked {
		t.Errorf("single member got %q picked=%v", id, picked)
	}
}

func TestPickResponderRules(t *testing.T) {
	now := time.Now()
	members := []contracts.ChannelMember{{BotID: "1", IsLead: true}, {BotID: "2"}, {BotID: "3"}}
	mk := func() map[string]contracts.Bot {
		return map[string]contracts.Bot{
			"1": {ID: "1", Name: "Chief", Handle: "chief", Label: "Lead", Instructions: "Coordinate the team."},
			"2": {ID: "2", Name: "Pip", Handle: "pip", Label: "Engineering", Instructions: "Fix bugs, review code."},
			"3": {ID: "3", Name: "Dot", Handle: "dot", Label: "Design", Instructions: "Design mockups."},
		}
	}
	cases := []struct {
		name     string
		text     string
		archive  string
		prev     string
		want     string
		wantPick bool
	}{
		{"archived best fit is skipped", "fix the engineering bugs", "2", "", "1", false},
		{"archived lead stands in", "good morning", "1", "", "2", false},
		{"continuity keeps previous bot", "and the second one?", "", "3", "3", true},
		{"continuity ignores lead as prev", "and the second one?", "", "1", "1", false},
		{"continuity skips archived prev", "and the second one?", "3", "3", "1", false},
		{"topic beats continuity", "fix the engineering bugs", "", "3", "2", true},
		{"digits only: no tokens, continuity", "42 1000", "", "2", "2", true},
		{"digits only, no prev", "42 1000", "", "", "1", false},
	}
	for _, c := range cases {
		bots := mk()
		if c.archive != "" {
			b := bots[c.archive]
			b.ArchivedAt = &now
			bots[c.archive] = b
		}
		id, picked, _ := pickResponder(c.text, members, bots, c.prev)
		if id != c.want || picked != c.wantPick {
			t.Errorf("%s: got %q,%v want %q,%v", c.name, id, picked, c.want, c.wantPick)
		}
	}
}

func TestPickStem(t *testing.T) {
	for in, want := range map[string]string{
		"bugs": "bug", "uses": "use", "tests": "test", "order": "order", "need": "need", "sing": "sing", "boxes": "box", "fixes": "fix", "files": "file",
		"stories": "story", "testing": "test", "class": "class", "status": "status", "analysis": "analysis",
		"engineering": "engineer", "layouts": "layout", "cat": "cat", "ties": "tie",
	} {
		if got := pickStem(in); got != want {
			t.Errorf("pickStem(%q)=%q want %q", in, got, want)
		}
	}
	if toks := pickTokens("order 12345 and 678"); toks["12345"] || toks["678"] || !toks["order"] {
		t.Errorf("digit tokens not ignored: %v", toks)
	}
}

func TestPrevChannelBot(t *testing.T) {
	now := time.Now()
	msgs := []contracts.Message{
		{Role: "assistant", AuthorBotID: "2", CreatedAt: now.Add(-3 * time.Minute)},
		{Role: "user", CreatedAt: now.Add(-2 * time.Minute)},
	}
	if got := prevChannelBot(msgs, now, 10*time.Minute); got != "2" {
		t.Errorf("recent = %q", got)
	}
	msgs[0].CreatedAt = now.Add(-30 * time.Minute)
	if got := prevChannelBot(msgs, now, 10*time.Minute); got != "" {
		t.Errorf("stale = %q", got)
	}
}

func TestMentionsMember(t *testing.T) {
	h := map[string]string{"1": "chief", "2": "pip"}
	for text, want := range map[string]bool{"@pip hi": true, "@everyone": true, "hi there": false, "@nobody": false, "a@pip.com": false} {
		if got := mentionsMember(text, h); got != want {
			t.Errorf("mentionsMember(%q)=%v want %v", text, got, want)
		}
	}
}

func TestNodeBotCreate(t *testing.T) {
	c := newChanEnv(t)
	taskID, run := c.runningTask(t, c.alice)

	body := map[string]any{"name": "Researcher", "role": "Research", "instructions": "find sources", "request_id": "c1"}
	if code, _ := c.post("/api/node/bots/create", "", body); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := c.post("/api/node/bots/create", c.node.token, body); code != 401 {
		t.Fatalf("the node token must not work: %d", code)
	}
	if code, _ := c.post("/api/node/bots/create", run+"x", body); code != 401 {
		t.Fatalf("tampered token: %d", code)
	}
	if code, m := c.post("/api/node/bots/create", run, map[string]any{"name": " "}); code != 400 || m["ok"] != false || m["code"] != "invalid_name" {
		t.Fatalf("empty name: %d %v", code, m)
	}

	code, m := c.post("/api/node/bots/create", run, body)
	bot, _ := m["bot"].(map[string]any)
	if code != 200 || m["ok"] != true || bot["id"] == "" || bot["handle"] != "researcher" || bot["name"] != "Researcher" || bot["label"] != "Research" || m["delivered"] != false {
		t.Fatalf("create: %d %v", code, m)
	}
	stored, err := c.st.(contracts.BotStore).GetBot(context.Background(), c.uid, bot["id"].(string))
	if err != nil || stored.NodeID != c.node.id || stored.Instructions != "find sources" {
		t.Fatalf("stored = %+v %v", stored, err)
	}
	// Idempotent per run + request_id.
	if code, m2 := c.post("/api/node/bots/create", run, body); code != 200 || m2["duplicate"] != true || m2["bot"].(map[string]any)["id"] != bot["id"] {
		t.Fatalf("duplicate: %d %v", code, m2)
	}

	// With a first task the new bot starts working on the node.
	code, m3 := c.post("/api/node/bots/create", run, map[string]any{"name": "Writer", "task": "draft the intro"})
	if code != 200 || m3["delivered"] != true || m3["task_id"] == "" {
		t.Fatalf("create with task: %d %v", code, m3)
	}
	var rd wire.RunData
	if fr := c.node.expect(wire.FrameRun); json.Unmarshal(fr.Data, &rd) != nil || rd.TaskID != m3["task_id"] {
		t.Fatalf("run = %+v", rd)
	}

	// 8 creations per run: 2 done, 6 more fit, the next is refused.
	for i := 0; i < 6; i++ {
		if code, m := c.post("/api/node/bots/create", run, map[string]any{"name": "Extra " + string(rune('A'+i))}); code != 200 {
			t.Fatalf("extra %d: %d %v", i, code, m)
		}
	}
	if code, m := c.post("/api/node/bots/create", run, map[string]any{"name": "Too many"}); code != 429 || m["code"] != contracts.GuardRunBotCap {
		t.Fatalf("cap: %d %v", code, m)
	}

	done := contracts.TaskDone
	now := time.Now().UTC()
	if _, err := c.st.UpdateTask(context.Background(), c.uid, taskID, contracts.TaskPatch{Status: &done, FinishedAt: &now}); err != nil {
		t.Fatal(err)
	}
	if code, _ := c.post("/api/node/bots/create", run, body); code != 403 {
		t.Fatalf("finished task: %d", code)
	}
}
