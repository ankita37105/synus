package httpapi

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func itemsOf(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, x := range m["items"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func (b *botHarness) defaultBot(tok string) string {
	b.t.Helper()
	return botsOf(b.must(200, b.call("GET", "/api/bots", tok, nil), "bots"))[0]["id"].(string)
}

// finishedTask stores a task of the bot that ended in status at `at`.
func (b *botHarness) finishedTask(uid, botID, title, status, origin, summary string, at time.Time) contracts.Task {
	b.t.Helper()
	ctx := context.Background()
	th, err := b.st.CreateThread(ctx, uid, contracts.Thread{Title: title, BotID: botID})
	if err != nil {
		b.t.Fatal(err)
	}
	tk, err := b.st.CreateTask(ctx, contracts.Task{
		ID: randomHex(8), UserID: uid, ThreadID: th.ID, NodeID: "cloud", Title: title,
		Status: contracts.TaskQueued, BotID: botID, Origin: origin,
	})
	if err != nil {
		b.t.Fatal(err)
	}
	run := contracts.TaskRunning
	if _, err := b.st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &run}); err != nil {
		b.t.Fatal(err)
	}
	if status != contracts.TaskRunning {
		if _, err := b.st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &status, FinishedAt: &at}); err != nil {
			b.t.Fatal(err)
		}
	}
	if summary != "" {
		if _, err := b.st.SetTaskSummary(ctx, uid, tk.ID, summary); err != nil {
			b.t.Fatal(err)
		}
	}
	tk, _ = b.st.GetTask(ctx, uid, tk.ID)
	return tk
}

func TestBoard_CRUDValidationAndIsolation(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("board@example.com")
	other := b.register("board2@example.com")
	botID := b.defaultBot(tok)
	otherBot := b.defaultBot(other)
	base := "/api/boards/" + botID + "/items"

	m := b.must(200, b.call("GET", base, tok, nil), "empty list")
	if len(itemsOf(m)) != 0 || m["board"].(map[string]any)["kind"] != "bot" {
		t.Fatalf("list = %v", m)
	}
	b.wantErr(404, "not_found", b.call("GET", "/api/boards/nope/items", tok, nil), "unknown board")
	b.wantErr(404, "not_found", b.call("GET", base, other, nil), "other user's board")
	b.wantErr(404, "not_found", b.call("POST", base, other, map[string]any{"title": "x"}), "other user's board create")

	b.wantErr(400, "invalid_title", b.call("POST", base, tok, map[string]any{"title": "  "}), "empty title")
	b.wantErr(400, "invalid_title", b.call("POST", base, tok, map[string]any{"title": strings.Repeat("t", 201)}), "long title")
	b.wantErr(400, "invalid_status", b.call("POST", base, tok, map[string]any{"title": "a", "status": "later"}), "status")
	b.wantErr(400, "invalid_assignee", b.call("POST", base, tok, map[string]any{"title": "a", "assignee_bot_id": otherBot}), "foreign assignee")
	b.wantErr(400, "reason_required", b.call("POST", base, tok, map[string]any{"title": "a", "status": "blocked"}), "blocked w/o reason")

	m = b.must(201, b.call("POST", base, tok, map[string]any{"title": " Write the post ", "assignee_bot_id": botID, "ref": "task-1"}), "create")
	it := m["item"].(map[string]any)
	id := it["id"].(string)
	if it["title"] != "Write the post" || it["status"] != "todo" || it["board_id"] != botID || it["assignee_bot_id"] != botID || it["ref"] != "task-1" {
		t.Fatalf("created = %v", it)
	}
	if len(b.eventKinds(kindBoardItem)) != 1 {
		t.Fatalf("board_item events = %d", len(b.eventKinds(kindBoardItem)))
	}

	m = b.must(200, b.call("PATCH", "/api/board-items/"+id, tok, map[string]any{"title": "Write the launch post", "sort": 4}), "patch")
	if it := m["item"].(map[string]any); it["title"] != "Write the launch post" || it["sort"].(float64) != 4 {
		t.Fatalf("patched = %v", it)
	}
	b.wantErr(400, "invalid_status", b.call("PATCH", "/api/board-items/"+id, tok, map[string]any{"status": "x"}), "patch status")
	b.wantErr(400, "invalid_title", b.call("PATCH", "/api/board-items/"+id, tok, map[string]any{"title": ""}), "patch title")
	b.wantErr(404, "not_found", b.call("PATCH", "/api/board-items/"+id, other, map[string]any{"title": "hijack"}), "foreign patch")
	b.wantErr(404, "not_found", b.call("POST", "/api/board-items/"+id+"/move", other, map[string]any{"status": "done"}), "foreign move")
	b.wantErr(404, "not_found", b.call("DELETE", "/api/board-items/"+id, other, nil), "foreign delete")

	m = b.must(200, b.call("POST", "/api/board-items/"+id+"/move", tok, map[string]any{"status": "in_progress"}), "move")
	if m["item"].(map[string]any)["status"] != "in_progress" {
		t.Fatalf("moved = %v", m)
	}
	b.wantErr(400, "reason_required", b.call("POST", "/api/board-items/"+id+"/move", tok, map[string]any{"status": "blocked"}), "block w/o reason")
	b.wantErr(400, "invalid_status", b.call("POST", "/api/board-items/"+id+"/move", tok, map[string]any{"status": ""}), "move w/o status")

	m = b.must(200, b.call("GET", base+"?status=in_progress&assignee="+botID, tok, nil), "filtered")
	if len(itemsOf(m)) != 1 {
		t.Fatalf("filtered = %v", m)
	}
	m = b.must(200, b.call("GET", base+"?status=done", tok, nil), "filtered done")
	if len(itemsOf(m)) != 0 {
		t.Fatalf("done = %v", m)
	}
	b.wantErr(400, "invalid_status", b.call("GET", base+"?status=zzz", tok, nil), "list bad status")

	b.must(204, b.call("DELETE", "/api/board-items/"+id, tok, nil), "delete")
	b.wantErr(404, "not_found", b.call("DELETE", "/api/board-items/"+id, tok, nil), "delete again")
	if ev := b.eventKinds(kindBoardItemDeleted); len(ev) != 1 || ev[0]["id"] != id || ev[0]["board_id"] != botID {
		t.Fatalf("deleted events = %v", ev)
	}
}

func TestBoard_BlockedMessageEventAndInbox(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("blocked@example.com")
	uid := userOfTok(t, b, tok)
	defID := b.defaultBot(tok)
	m := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": "Writer", "node_id": "cloud"}), "bot")
	writer := m["bot"].(map[string]any)["id"].(string)

	// A project board: the blocked line goes to the assignee's chat.
	prj, err := b.st.CreateProject(context.Background(), contracts.Project{UserID: uid, Name: "Launch", Slug: "launch"})
	if err != nil {
		t.Fatal(err)
	}
	m = b.must(201, b.call("POST", "/api/boards/"+prj.ID+"/items", tok, map[string]any{"title": "Pick a domain", "assignee_bot_id": writer}), "create")
	id := m["item"].(map[string]any)["id"].(string)
	if m := b.must(200, b.call("GET", "/api/boards/"+prj.ID+"/items", tok, nil), "project board"); m["board"].(map[string]any)["kind"] != "project" {
		t.Fatalf("board = %v", m["board"])
	}
	if len(b.eventKinds(kindBoardBlocked)) != 0 {
		t.Fatal("blocked event before blocking")
	}

	b.must(200, b.call("POST", "/api/board-items/"+id+"/move", tok, map[string]any{"status": "blocked", "blocked_reason": "Which domain do you own?"}), "block")
	evs := b.eventKinds(kindBoardBlocked)
	if len(evs) != 1 {
		t.Fatalf("board_blocked events = %v", evs)
	}
	threadID, _ := evs[0]["thread_id"].(string)
	if threadID == "" || evs[0]["item"].(map[string]any)["id"] != id {
		t.Fatalf("event = %v", evs[0])
	}
	th, err := b.st.GetThread(context.Background(), uid, threadID)
	if err != nil || th.BotID != writer || th.Kind != contracts.ThreadKindDM {
		t.Fatalf("thread = %+v err %v (want the writer's DM)", th, err)
	}
	msgs, _ := b.st.ListMessages(context.Background(), uid, threadID)
	if len(msgs) != 1 || msgs[0].Role != "system" || msgs[0].AuthorKind != contracts.AuthorSystem ||
		msgs[0].Content != "Blocked: Pick a domain — Which domain do you own?" {
		t.Fatalf("messages = %+v", msgs)
	}
	var sawMsg bool
	b.mu.Lock()
	for _, e := range b.events {
		if e.Kind == "message" && e.ThreadID == threadID {
			sawMsg = true
		}
	}
	b.mu.Unlock()
	if !sawMsg {
		t.Fatal("system message was not published")
	}

	// Staying blocked (a patch that keeps the status) does not notify again.
	b.must(200, b.call("PATCH", "/api/board-items/"+id, tok, map[string]any{"title": "Pick a domain name"}), "patch")
	if len(b.eventKinds(kindBoardBlocked)) != 1 {
		t.Fatal("renaming a blocked item notified again")
	}

	// Inbox shows it; moving on drops it.
	m = b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox")
	inbox := m["items"].([]any)
	if len(inbox) != 1 || m["counts"].(map[string]any)["blocked"].(float64) != 1 {
		t.Fatalf("inbox = %v", m)
	}
	row := inbox[0].(map[string]any)
	if row["kind"] != "blocked" || row["item_id"] != id || row["bot_id"] != writer || row["text"] != "Which domain do you own?" {
		t.Fatalf("inbox row = %v", row)
	}
	b.must(200, b.call("POST", "/api/board-items/"+id+"/move", tok, map[string]any{"status": "in_progress"}), "unblock")
	m = b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox again")
	if len(m["items"].([]any)) != 0 || m["counts"].(map[string]any)["blocked"].(float64) != 0 {
		t.Fatalf("inbox after = %v", m)
	}

	// An unassigned item on a project board goes to the default bot's chat; a
	// bot board's item goes to that bot's chat.
	m = b.must(201, b.call("POST", "/api/boards/"+prj.ID+"/items", tok, map[string]any{"title": "Budget", "status": "blocked", "blocked_reason": "need a number"}), "create blocked")
	_ = m
	evs = b.eventKinds(kindBoardBlocked)
	th, _ = b.st.GetThread(context.Background(), uid, evs[1]["thread_id"].(string))
	if th.BotID != defID {
		t.Fatalf("unassigned project item chat = bot %q, want default %q", th.BotID, defID)
	}
	b.must(201, b.call("POST", "/api/boards/"+writer+"/items", tok, map[string]any{"title": "Own task", "status": "blocked", "blocked_reason": "stuck"}), "bot board blocked")
	evs = b.eventKinds(kindBoardBlocked)
	th, _ = b.st.GetThread(context.Background(), uid, evs[2]["thread_id"].(string))
	if th.BotID != writer {
		t.Fatalf("bot board chat = bot %q, want %q", th.BotID, writer)
	}
}

func TestBoard_NodeRoutes(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("nodeboard@example.com")
	uid := userOfTok(t, b, tok)
	botID := b.defaultBot(tok)
	ctx := context.Background()
	n, err := b.st.CreateNode(ctx, contracts.Node{ID: "n1", UserID: uid, Name: "alpha", Host: "10.0.0.1", Port: 22})
	if err != nil {
		t.Fatal(err)
	}
	th, err := b.st.CreateThread(ctx, uid, contracts.Thread{Title: "t", BotID: botID})
	if err != nil {
		t.Fatal(err)
	}
	task, err := b.st.CreateTask(ctx, contracts.Task{ID: "task1", UserID: uid, ThreadID: th.ID, NodeID: n.ID, Title: "run", Status: contracts.TaskQueued, BotID: botID})
	if err != nil {
		t.Fatal(err)
	}
	run := contracts.TaskRunning
	if _, err := b.st.UpdateTask(ctx, uid, task.ID, contracts.TaskPatch{Status: &run}); err != nil {
		t.Fatal(err)
	}
	srv := &server{signer: newTokenSigner(testSecret)}
	scoped := srv.mintScopedLLMToken(llmClaims{User: uid, Node: n.ID, Task: task.ID, Secret: "k1", Exp: time.Now().Add(time.Hour).Unix()})

	b.wantErr(401, "unauthorized", b.call("GET", "/api/node/board", "", nil), "no token")
	b.wantErr(401, "unauthorized", b.call("GET", "/api/node/board", scoped+"x", nil), "forged token")
	b.wantErr(401, "unauthorized", b.call("GET", "/api/node/board", tok, nil), "user session token")

	m := b.must(201, b.call("POST", "/api/node/board", scoped, map[string]any{"title": "Draft outline", "ref": "task1"}), "add")
	it := m["item"].(map[string]any)
	if it["board_id"] != botID || it["assignee_bot_id"] != botID || it["status"] != "todo" {
		t.Fatalf("added = %v", it)
	}
	id := it["id"].(string)
	b.wantErr(400, "invalid_title", b.call("POST", "/api/node/board", scoped, map[string]any{"title": ""}), "empty title")
	b.wantErr(404, "not_found", b.call("POST", "/api/node/board", scoped, map[string]any{"board": "nope", "title": "x"}), "unknown board")
	b.wantErr(400, "invalid_assignee", b.call("POST", "/api/node/board", scoped, map[string]any{"title": "x", "assignee": "nope"}), "assignee")

	m = b.must(200, b.call("GET", "/api/node/board", scoped, nil), "list")
	if m["board_id"] != botID || len(itemsOf(m)) != 1 {
		t.Fatalf("list = %v", m)
	}
	m = b.must(200, b.call("POST", "/api/node/board/"+id+"/move", scoped, map[string]any{"status": "blocked", "reason": "need the API key"}), "block")
	if m["item"].(map[string]any)["blocked_reason"] != "need the API key" {
		t.Fatalf("moved = %v", m)
	}
	if len(b.eventKinds(kindBoardBlocked)) != 1 {
		t.Fatal("node block did not emit board_blocked")
	}
	// Moving a blocked item to blocked again keeps its reason and does not notify twice.
	b.must(200, b.call("POST", "/api/node/board/"+id+"/move", scoped, map[string]any{"status": "blocked"}), "block again")
	if len(b.eventKinds(kindBoardBlocked)) != 1 {
		t.Fatal("blocking twice notified twice")
	}
	b.must(200, b.call("POST", "/api/node/board/"+id+"/move", scoped, map[string]any{"status": "done"}), "done")
}

func TestBoard_NodeRoutesNeedLiveTaskAndOwnBoards(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("nodeboard2@example.com")
	uid := userOfTok(t, b, tok)
	botID := b.defaultBot(tok)
	ctx := context.Background()
	n, _ := b.st.CreateNode(ctx, contracts.Node{ID: "n2", UserID: uid, Name: "beta", Host: "10.0.0.2", Port: 22})
	other := b.register("nodeboard3@example.com")
	otherUID := userOfTok(t, b, other)
	otherBot := b.defaultBot(other)
	_ = otherUID
	srv := &server{signer: newTokenSigner(testSecret)}
	mkTask := func(id, status string, project string) string {
		th, _ := b.st.CreateThread(ctx, uid, contracts.Thread{Title: id, BotID: botID})
		if _, err := b.st.CreateTask(ctx, contracts.Task{ID: id, UserID: uid, ThreadID: th.ID, NodeID: n.ID, Title: id, Status: contracts.TaskQueued, BotID: botID, ProjectID: project}); err != nil {
			t.Fatal(err)
		}
		run := contracts.TaskRunning
		_, _ = b.st.UpdateTask(ctx, uid, id, contracts.TaskPatch{Status: &run})
		if status != contracts.TaskRunning {
			fin := time.Now().Add(-time.Hour)
			if _, err := b.st.UpdateTask(ctx, uid, id, contracts.TaskPatch{Status: &status, FinishedAt: &fin}); err != nil {
				t.Fatal(err)
			}
		}
		return srv.mintScopedLLMToken(llmClaims{User: uid, Node: n.ID, Task: id, Secret: "k", Exp: time.Now().Add(time.Hour).Unix()})
	}
	finished := mkTask("old", contracts.TaskDone, "")
	b.wantErr(403, "task_not_active", b.call("GET", "/api/node/board", finished, nil), "finished task")

	prj, err := b.st.CreateProject(ctx, contracts.Project{UserID: uid, Name: "P", Slug: "p"})
	if err != nil {
		t.Fatal(err)
	}
	plain := mkTask("plain", contracts.TaskRunning, "")
	b.wantErr(403, "forbidden", b.call("GET", "/api/node/board?board="+prj.ID, plain, nil), "project the task is not in")
	b.wantErr(404, "not_found", b.call("GET", "/api/node/board?board="+otherBot, plain, nil), "other user's bot")
	inPrj := mkTask("inprj", contracts.TaskRunning, prj.ID)
	b.must(201, b.call("POST", "/api/node/board", inPrj, map[string]any{"board": prj.ID, "title": "Project card"}), "project add")
	m := b.must(200, b.call("GET", "/api/node/board?board="+prj.ID+"&status=todo", inPrj, nil), "project list")
	if len(itemsOf(m)) != 1 {
		t.Fatalf("project list = %v", m)
	}
}

func TestWorklog_Tasks(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("worklog@example.com")
	other := b.register("worklog2@example.com")
	uid := userOfTok(t, b, tok)
	defID := b.defaultBot(tok)
	m := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{"name": "Second", "node_id": "cloud"}), "bot")
	second := m["bot"].(map[string]any)["id"].(string)
	now := time.Now()
	b.finishedTask(uid, defID, "Morning sweep", contracts.TaskDone, contracts.OriginRoutine, "all clear", now.Add(-3*time.Hour))
	b.finishedTask(uid, defID, "Fix the build", contracts.TaskFailed, "", "", now.Add(-2*time.Hour))
	b.finishedTask(uid, second, "Not mine", contracts.TaskDone, "", "", now.Add(-time.Hour))
	bm := b.must(201, b.call("POST", "/api/boards/"+defID+"/items", tok, map[string]any{"title": "Card", "assignee_bot_id": defID}), "card")
	_ = bm

	m = b.must(200, b.call("GET", "/api/bots/"+defID+"/worklog", tok, nil), "worklog")
	es := m["entries"].([]any)
	if len(es) != 3 || m["next_before"] != nil {
		t.Fatalf("entries = %v", m)
	}
	first := es[0].(map[string]any)
	if first["kind"] != "board" || es[1].(map[string]any)["title"] != "Fix the build" {
		t.Fatalf("order = %v", es)
	}
	last := es[2].(map[string]any)
	if last["kind"] != "task" || last["origin"] != "routine" || last["summary"] != "all clear" || last["status"] != "done" || last["task_id"] == "" {
		t.Fatalf("task entry = %v", last)
	}

	// Paging: limit 1 hands back a cursor that continues the list.
	m = b.must(200, b.call("GET", "/api/bots/"+defID+"/worklog?limit=2", tok, nil), "page 1")
	if len(m["entries"].([]any)) != 2 || m["next_before"] == nil {
		t.Fatalf("page 1 = %v", m)
	}
	cur := int64(m["next_before"].(float64))
	m = b.must(200, b.call("GET", "/api/bots/"+defID+"/worklog?limit=2&before="+itoa(cur), tok, nil), "page 2")
	if es := m["entries"].([]any); len(es) != 1 || es[0].(map[string]any)["title"] != "Morning sweep" {
		t.Fatalf("page 2 = %v", m)
	}
	b.wantErr(400, "invalid_limit", b.call("GET", "/api/bots/"+defID+"/worklog?limit=0", tok, nil), "limit")
	b.wantErr(400, "invalid_before", b.call("GET", "/api/bots/"+defID+"/worklog?before=x", tok, nil), "before")
	b.wantErr(404, "not_found", b.call("GET", "/api/bots/"+defID+"/worklog", other, nil), "foreign bot")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestInbox_ApprovalsFailuresResults(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("inbox@example.com")
	uid := userOfTok(t, b, tok)
	defID := b.defaultBot(tok)
	now := time.Now()
	b.finishedTask(uid, defID, "Needs OK", contracts.TaskWaiting, "", "", now)
	b.finishedTask(uid, defID, "Broke", contracts.TaskFailed, "", "", now.Add(-time.Hour))
	b.finishedTask(uid, defID, "Ancient failure", contracts.TaskFailed, "", "", now.Add(-10*24*time.Hour))
	b.finishedTask(uid, defID, "Weekly report", contracts.TaskDone, contracts.OriginRoutine, "Revenue is up.", now.Add(-2*time.Hour))
	b.finishedTask(uid, defID, "Routine, no summary", contracts.TaskDone, contracts.OriginRoutine, "", now.Add(-2*time.Hour))
	b.finishedTask(uid, defID, "Plain chat", contracts.TaskDone, "", "done it", now.Add(-2*time.Hour))

	m := b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox")
	c := m["counts"].(map[string]any)
	if c["approvals"].(float64) != 1 || c["failed"].(float64) != 1 || c["results"].(float64) != 1 || c["blocked"].(float64) != 0 {
		t.Fatalf("counts = %v, items %v", c, m["items"])
	}
	kinds := map[string]string{}
	for _, x := range m["items"].([]any) {
		r := x.(map[string]any)
		kinds[r["kind"].(string)] = r["title"].(string)
	}
	if kinds["approval"] != "Needs OK" || kinds["failed_run"] != "Broke" || kinds["routine_result"] != "Weekly report" {
		t.Fatalf("kinds = %v", kinds)
	}
	b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox")
	if rec := b.call("GET", "/api/inbox", "", nil); rec.Code != 401 {
		t.Fatalf("anonymous inbox = %d", rec.Code)
	}
}

func TestBrief_SettingsValidation(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("briefset@example.com")
	m := b.must(200, b.call("GET", "/api/me/brief-settings", tok, nil), "defaults")
	if m["enabled"] != true || m["time"] != "08:00" {
		t.Fatalf("defaults = %v", m)
	}
	for _, bad := range []string{"", "8:00", "25:00", "08:60", "0800", "08:00:00", "ab:cd"} {
		b.wantErr(400, "invalid_time", b.call("PUT", "/api/me/brief-settings", tok, map[string]any{"enabled": true, "time": bad}), "time "+bad)
	}
	b.wantErr(400, "invalid_tz", b.call("PUT", "/api/me/brief-settings", tok, map[string]any{"enabled": true, "time": "07:30", "tz": "Mars/Base"}), "tz")
	m = b.must(200, b.call("PUT", "/api/me/brief-settings", tok, map[string]any{"enabled": false, "time": "07:30", "tz": "Europe/Berlin"}), "save")
	if m["enabled"] != false || m["time"] != "07:30" || m["tz"] != "Europe/Berlin" {
		t.Fatalf("saved = %v", m)
	}
	m = b.must(200, b.call("GET", "/api/me/brief-settings", tok, nil), "reload")
	if m["time"] != "07:30" || m["tz"] != "Europe/Berlin" || m["enabled"] != false {
		t.Fatalf("reloaded = %v", m)
	}
}

func TestBrief_APIAndScheduler(t *testing.T) {
	b := newBotHarness(t)
	quiet := b.register("quiet@example.com")
	busy := b.register("busy@example.com")
	quietUID, busyUID := userOfTok(t, b, quiet), userOfTok(t, b, busy)
	quietBot, busyBot := b.defaultBot(quiet), b.defaultBot(busy)
	srv := &server{deps: Deps{Store: b.st, Publish: func(_ string, e contracts.SyncEvent) {
		b.mu.Lock()
		b.events = append(b.events, e)
		b.mu.Unlock()
	}}}
	ctx := context.Background()
	bs := b.st.(contracts.BriefStore)
	// A 10:00 UTC slot just after the real clock: items made below carry real timestamps.
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(10 * time.Hour)
	if !now.After(time.Now()) {
		now = now.Add(24 * time.Hour)
	}

	b.finishedTask(busyUID, busyBot, "Ship release", contracts.TaskDone, "", "Released v2.", now.Add(-time.Hour))
	b.finishedTask(busyUID, busyBot, "Flaky deploy", contracts.TaskFailed, "", "", now.Add(-2*time.Hour))
	b.must(201, b.call("POST", "/api/boards/"+busyBot+"/items", busy, map[string]any{"title": "Pick a name", "status": "blocked", "blocked_reason": "need your call"}), "blocked item")

	// On demand: sections, and a window that excludes everything is quiet.
	m := b.must(200, b.call("GET", "/api/brief?since=1", busy, nil), "brief")
	sec := m["sections"].(map[string]any)
	if m["quiet"] != false || len(sec["happened"].([]any)) != 1 || len(sec["needs_you"].([]any)) != 1 || len(sec["blocked"].([]any)) != 1 {
		t.Fatalf("brief = %v", m)
	}
	m = b.must(200, b.call("GET", "/api/brief?since="+itoa(now.Add(time.Hour).Unix()), busy, nil), "empty window")
	if m["quiet"] != true || len(m["sections"].(map[string]any)["happened"].([]any)) != 0 {
		t.Fatalf("future window = %v", m)
	}
	b.wantErr(400, "invalid_since", b.call("GET", "/api/brief?since=abc", busy, nil), "since")

	// Before the brief time nothing is due.
	srv.runBriefOnce(ctx, now.Add(-3*time.Hour))
	if cfg, _ := bs.GetBriefSettings(ctx, busyUID); !cfg.LastSentAt.IsZero() {
		t.Fatal("a brief went out before its time")
	}

	// At 10:00: the quiet user gets nothing but is marked; the busy user gets one DM message.
	srv.runBriefOnce(ctx, now)
	cfg, _ := bs.GetBriefSettings(ctx, quietUID)
	if !cfg.LastSentAt.Equal(now) {
		t.Fatalf("quiet user not marked: %+v", cfg)
	}
	if bot, _ := b.st.(contracts.BotStore).GetBot(ctx, quietUID, quietBot); bot.DMThreadID != "" {
		t.Fatal("a quiet brief created a chat")
	}
	cfg, _ = bs.GetBriefSettings(ctx, busyUID)
	if !cfg.LastSentAt.Equal(now) {
		t.Fatalf("busy user not marked: %+v", cfg)
	}
	bot, _ := b.st.(contracts.BotStore).GetBot(ctx, busyUID, busyBot)
	if bot.DMThreadID == "" {
		t.Fatal("busy brief has no chat")
	}
	all, _ := b.st.ListMessages(ctx, busyUID, bot.DMThreadID)
	briefs := func(in []contracts.Message) (out []contracts.Message) {
		for _, m := range in { // the blocked item also left a system line in this chat
			if m.Role == "assistant" {
				out = append(out, m)
			}
		}
		return out
	}
	msgs := briefs(all)
	if len(msgs) != 1 || msgs[0].Role != "assistant" || msgs[0].AuthorKind != contracts.AuthorBot || msgs[0].AuthorBotID != busyBot ||
		!strings.Contains(msgs[0].Content, "Ship release") || !strings.Contains(msgs[0].Content, "Flaky deploy") || !strings.Contains(msgs[0].Content, "Pick a name") {
		t.Fatalf("brief messages = %+v", msgs)
	}

	// Same day again: nothing more. Next day with nothing new: quiet, still one message.
	srv.runBriefOnce(ctx, now.Add(time.Hour))
	srv.runBriefOnce(ctx, now.Add(24*time.Hour))
	all, _ = b.st.ListMessages(ctx, busyUID, bot.DMThreadID)
	msgs = briefs(all)
	if len(msgs) != 1 {
		t.Fatalf("messages after quiet days = %d", len(msgs))
	}
	if cfg, _ := bs.GetBriefSettings(ctx, busyUID); !cfg.LastSentAt.Equal(now.Add(24 * time.Hour)) {
		t.Fatalf("not marked on the quiet day: %+v", cfg)
	}

	// Disabled users and other time zones: 10:00 UTC is 05:00 in New York, not yet 08:00.
	b.must(200, b.call("PUT", "/api/me/brief-settings", quiet, map[string]any{"enabled": true, "time": "08:00", "tz": "America/New_York"}), "tz")
	b.finishedTask(quietUID, quietBot, "Late work", contracts.TaskDone, "", "ok", now.Add(48*time.Hour+30*time.Minute))
	srv.runBriefOnce(ctx, now.Add(48*time.Hour)) // 05:00 New York (winter)
	if bot, _ := b.st.(contracts.BotStore).GetBot(ctx, quietUID, quietBot); bot.DMThreadID != "" {
		t.Fatal("brief sent before the user's local time")
	}
	srv.runBriefOnce(ctx, now.Add(51*time.Hour)) // 08:00 New York
	bot, _ = b.st.(contracts.BotStore).GetBot(ctx, quietUID, quietBot)
	if bot.DMThreadID == "" {
		t.Fatal("brief not sent at the user's local time")
	}
}

func TestInbox_RecencyDedupeAndDismiss(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("inboxdismiss@example.com")
	other := b.register("inboxother@example.com")
	uid := userOfTok(t, b, tok)
	bot := b.defaultBot(tok)
	now := time.Now()

	// an old failure, two failures of one thread, one failure elsewhere, a routine result
	b.finishedTask(uid, bot, "Ancient", contracts.TaskFailed, "", "", now.Add(-inboxWindow-time.Hour))
	ctx := context.Background()
	th, err := b.st.CreateThread(ctx, uid, contracts.Thread{Title: "Flaky", BotID: bot})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(thread, title, status, origin string, at time.Time) contracts.Task {
		tk, err := b.st.CreateTask(ctx, contracts.Task{ID: randomHex(8), UserID: uid, ThreadID: thread, NodeID: "cloud", Title: title,
			Status: contracts.TaskQueued, BotID: bot, Origin: origin})
		if err != nil {
			t.Fatal(err)
		}
		run := contracts.TaskRunning
		if _, err := b.st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &run}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &status, FinishedAt: &at}); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	f1 := mk(th.ID, "Flaky", contracts.TaskFailed, "", now.Add(-3*time.Hour))
	f2 := mk(th.ID, "Flaky", contracts.TaskFailed, "", now.Add(-time.Hour))
	b.finishedTask(uid, bot, "Other", contracts.TaskFailed, "", "", now.Add(-2*time.Hour))
	res := b.finishedTask(uid, bot, "Morning digest", contracts.TaskDone, contracts.OriginRoutine, "All quiet", now.Add(-time.Hour))
	b.finishedTask(uid, bot, "Old digest", contracts.TaskDone, contracts.OriginRoutine, "stale", now.Add(-inboxWindow-time.Hour))

	m := b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox")
	counts := m["counts"].(map[string]any)
	if counts["failed"].(float64) != 2 || counts["results"].(float64) != 1 {
		t.Fatalf("counts = %v", counts)
	}
	var flaky map[string]any
	for _, it := range itemsOf(m) {
		if it["kind"] == "failed_run" && it["title"] == "Flaky" {
			flaky = it
		}
	}
	if flaky == nil || flaky["count"].(float64) != 2 || flaky["task_id"] != f2.ID || len(flaky["ids"].([]any)) != 2 || flaky["dismissable"] != true {
		t.Fatalf("flaky row = %v", flaky)
	}

	// dismiss one row: both collapsed runs go
	b.must(200, b.call("POST", "/api/inbox/dismiss", tok, map[string]any{"ids": flaky["ids"]}), "dismiss row")
	m = b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox 2")
	if m["counts"].(map[string]any)["failed"].(float64) != 1 {
		t.Fatalf("after dismiss = %v", m["counts"])
	}
	// a new failure of the same thread comes back, alone
	f3 := mk(th.ID, "Flaky", contracts.TaskFailed, "", now)
	m = b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox 3")
	if m["counts"].(map[string]any)["failed"].(float64) != 2 {
		t.Fatalf("new failure hidden: %v", m["counts"])
	}
	for _, it := range itemsOf(m) {
		if it["title"] == "Flaky" && (it["task_id"] != f3.ID || it["count"].(float64) != 1) {
			t.Fatalf("new failure row = %v (old %s %s)", it, f1.ID, f2.ID)
		}
	}

	// another user cannot see or be affected by it; bad ids are refused
	if o := b.must(200, b.call("GET", "/api/inbox", other, nil), "other"); len(o["items"].([]any)) != 0 {
		t.Fatalf("other sees %v", o)
	}
	b.must(400, b.call("POST", "/api/inbox/dismiss", tok, map[string]any{"ids": []string{"approval:x"}}), "approval id")
	b.must(400, b.call("POST", "/api/inbox/dismiss", tok, map[string]any{"kind": "approval"}), "approval kind")

	// dismiss all failed, then the result
	b.must(200, b.call("POST", "/api/inbox/dismiss", tok, map[string]any{"kind": "failed_run"}), "dismiss all failed")
	m = b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox 4")
	if c := m["counts"].(map[string]any); c["failed"].(float64) != 0 || c["results"].(float64) != 1 {
		t.Fatalf("after all failed = %v", c)
	}
	b.must(200, b.call("POST", "/api/inbox/dismiss", tok, map[string]any{"ids": []string{"result:" + res.ID}}), "dismiss result")
	m = b.must(200, b.call("GET", "/api/inbox", tok, nil), "inbox 5")
	if len(m["items"].([]any)) != 0 {
		t.Fatalf("inbox should be empty: %v", m)
	}
}
