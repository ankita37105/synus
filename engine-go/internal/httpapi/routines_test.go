package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/wire"
)

// fakeRoutineOrch stands in for the orch runtime: it records what the HTTP
// layer asks of it and creates the run rows itself.
type fakeRoutineOrch struct {
	mu      sync.Mutex
	st      contracts.Store
	runs    []orch.RoutineRunInput
	changed []contracts.Routine
	lines   []map[string]any
	texts   []string
}

func (f *fakeRoutineOrch) RunRoutineNow(ctx context.Context, userID, routineID string, in orch.RoutineRunInput) (contracts.RoutineRun, error) {
	rs := f.st.(contracts.RoutineStore)
	rt, err := rs.GetRoutine(ctx, userID, routineID)
	if err != nil {
		return contracts.RoutineRun{}, err
	}
	f.mu.Lock()
	f.runs = append(f.runs, in)
	f.mu.Unlock()
	return rs.CreateRoutineRun(ctx, contracts.RoutineRun{RoutineID: rt.ID, UserID: userID, BotID: rt.BotID,
		Kind: in.Kind, TriggerID: in.TriggerID, EventID: in.EventID})
}

func (f *fakeRoutineOrch) RoutineChanged(_ context.Context, r contracts.Routine) {
	f.mu.Lock()
	f.changed = append(f.changed, r)
	f.mu.Unlock()
}

func (f *fakeRoutineOrch) PostSystemLine(_ context.Context, _, _, content string, meta map[string]any) (contracts.Message, error) {
	f.mu.Lock()
	f.lines = append(f.lines, meta)
	f.texts = append(f.texts, content)
	f.mu.Unlock()
	return contracts.Message{}, nil
}

func (f *fakeRoutineOrch) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runs)
}

func useFakeRoutineOrch(t *testing.T, e *e2e) *fakeRoutineOrch {
	t.Helper()
	f := &fakeRoutineOrch{st: e.st}
	routineOrchOverride = f
	t.Cleanup(func() { routineOrchOverride = nil })
	return f
}

func defaultBot(t *testing.T, e *e2e, tok string) string {
	t.Helper()
	code, m := e.do("GET", "/api/bots", tok, nil)
	e.expectStatus(200, "", code, m, "bots")
	for _, b := range m["bots"].([]any) {
		bm := b.(map[string]any)
		if bm["is_default"] == true {
			return bm["id"].(string)
		}
	}
	t.Fatalf("no default bot: %v", m)
	return ""
}

func newRoutine(t *testing.T, e *e2e, tok, bot string, extra map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{"name": "Morning brief", "instruction": "Summarise my inbox",
		"schedules": []map[string]any{{"cron": "0 9 * * 1-5", "tz": "Europe/Berlin"}}}
	for k, v := range extra {
		body[k] = v
	}
	code, m := e.do("POST", "/api/bots/"+bot+"/routines", tok, body)
	e.expectStatus(201, "", code, m, "create routine")
	return m
}

func TestE2E_Routines_CRUD(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	fo := useFakeRoutineOrch(t, e)
	tok, other := e.user("r1@example.com"), e.user("r2@example.com")
	bot := defaultBot(t, e, tok)

	rt := newRoutine(t, e, tok, bot, nil)
	id := rt["id"].(string)
	if rt["bot_id"] != bot || rt["enabled"] != true || rt["created_by"] != "user" || rt["next_run_at"] == nil {
		t.Fatalf("routine = %v", rt)
	}
	if len(fo.changed) != 1 {
		t.Fatalf("RoutineChanged calls = %d", len(fo.changed))
	}

	// validation
	for name, body := range map[string]map[string]any{
		"name empty":      {"name": " ", "instruction": "x"},
		"name long":       {"name": strings.Repeat("n", 81), "instruction": "x"},
		"instr missing":   {"name": "n"},
		"instr long":      {"name": "n", "instruction": strings.Repeat("x", 8001)},
		"bad cron":        {"name": "n", "instruction": "x", "schedules": []map[string]any{{"cron": "nonsense"}}},
		"bad tz":          {"name": "n", "instruction": "x", "schedules": []map[string]any{{"cron": "0 9 * * *", "tz": "Mars/Base"}}},
		"too frequent":    {"name": "n", "instruction": "x", "schedules": []map[string]any{{"cron": "* * * * *"}}},
		"unknown field":   {"name": "n", "instruction": "x", "bogus": 1},
		"too many sched.": {"name": "n", "instruction": "x", "schedules": manySchedules(9)},
	} {
		code, m := e.do("POST", "/api/bots/"+bot+"/routines", tok, body)
		if code != 400 {
			t.Fatalf("%s: %d %v", name, code, m)
		}
		if strings.Contains(name, "cron") || strings.Contains(name, "tz") || strings.Contains(name, "frequent") || strings.Contains(name, "sched") {
			if errCodeOf(m) != "invalid_schedule" {
				t.Fatalf("%s: code %q", name, errCodeOf(m))
			}
		}
	}

	// list + get (with runs)
	code, m := e.do("GET", "/api/bots/"+bot+"/routines", tok, nil)
	e.expectStatus(200, "", code, m, "list")
	if l := m["routines"].([]any); len(l) != 1 {
		t.Fatalf("list = %v", m)
	}
	code, m = e.do("GET", "/api/routines?bot="+bot, tok, nil)
	e.expectStatus(200, "", code, m, "list all")
	if l := m["routines"].([]any); len(l) != 1 {
		t.Fatalf("list all = %v", m)
	}
	code, m = e.do("GET", "/api/routines/"+id, tok, nil)
	e.expectStatus(200, "", code, m, "get")
	if m["id"] != id || m["triggers"] == nil {
		t.Fatalf("get = %v", m)
	}

	// test run
	code, m = e.do("POST", "/api/routines/"+id+"/test", tok, nil)
	e.expectStatus(202, "", code, m, "test run")
	if m["run"].(map[string]any)["kind"] != "test" || fo.runCount() != 1 {
		t.Fatalf("test run = %v", m)
	}
	code, m = e.do("GET", "/api/routines/"+id+"/runs?limit=5", tok, nil)
	e.expectStatus(200, "", code, m, "runs")
	if l := m["runs"].([]any); len(l) != 1 {
		t.Fatalf("runs = %v", m)
	}
	code, m = e.do("GET", "/api/routines/"+id, tok, nil)
	if runs, _ := m["runs"].([]any); len(runs) != 1 {
		t.Fatalf("get runs = %v", m)
	}

	// patch: disabling clears next_run_at, enabling brings it back
	code, m = e.do("PATCH", "/api/routines/"+id, tok, map[string]any{"enabled": false, "name": "Renamed"})
	e.expectStatus(200, "", code, m, "patch")
	if m["enabled"] != false || m["next_run_at"] != nil || m["name"] != "Renamed" {
		t.Fatalf("patched = %v", m)
	}
	code, m = e.do("PATCH", "/api/routines/"+id, tok, map[string]any{"enabled": true})
	if code != 200 || m["next_run_at"] == nil {
		t.Fatalf("re-enabled = %d %v", code, m)
	}
	if code, m = e.do("PATCH", "/api/routines/"+id, tok, map[string]any{}); code != 400 {
		t.Fatalf("empty patch = %d %v", code, m)
	}
	if code, m = e.do("PATCH", "/api/routines/"+id, tok, map[string]any{"schedules": []map[string]any{{"cron": "bad"}}}); code != 400 || errCodeOf(m) != "invalid_schedule" {
		t.Fatalf("bad schedule patch = %d %v", code, m)
	}

	// another user sees 404 everywhere
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/routines/" + id}, {"PATCH", "/api/routines/" + id}, {"DELETE", "/api/routines/" + id},
		{"POST", "/api/routines/" + id + "/test"}, {"GET", "/api/routines/" + id + "/runs"},
		{"GET", "/api/routines/" + id + "/triggers"}, {"POST", "/api/routines/" + id + "/triggers"},
		{"GET", "/api/bots/" + bot + "/routines"}, {"POST", "/api/bots/" + bot + "/routines"},
		{"GET", "/api/bots/" + bot + "/usage"},
	} {
		var body any
		if c.method == "PATCH" || c.method == "POST" {
			body = map[string]any{"name": "x", "instruction": "y", "enabled": false}
			if strings.HasSuffix(c.path, "/triggers") {
				body = map[string]any{"name": "x"}
			}
		}
		if code, _ := e.do(c.method, c.path, other, body); code != 404 {
			t.Fatalf("%s %s as other user: %d", c.method, c.path, code)
		}
	}

	// archived bot refuses new routines
	code, m = e.do("POST", "/api/bots", tok, map[string]any{"name": "Old"})
	e.expectStatus(201, "", code, m, "bot")
	old := m["bot"].(map[string]any)["id"].(string)
	if code, m = e.do("DELETE", "/api/bots/"+old, tok, nil); code >= 300 {
		t.Fatalf("archive: %d %v", code, m)
	}
	code, m = e.do("POST", "/api/bots/"+old+"/routines", tok, map[string]any{"name": "n", "instruction": "x"})
	e.expectStatus(409, "bot_archived", code, m, "archived bot")

	// delete
	if code, _ = e.do("DELETE", "/api/routines/"+id, tok, nil); code != 204 {
		t.Fatalf("delete = %d", code)
	}
	if code, _ = e.do("GET", "/api/routines/"+id, tok, nil); code != 404 {
		t.Fatalf("after delete = %d", code)
	}
}

func manySchedules(n int) []map[string]any {
	var out []map[string]any
	for i := 0; i < n; i++ {
		out = append(out, map[string]any{"cron": "0 9 * * *"})
	}
	return out
}

// ---- node routes ----

func TestE2E_Routines_NodeRoutes(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	fo := useFakeRoutineOrch(t, e)
	tok := e.user("rn@example.com")
	uid := userIDOf(t, e, tok)
	bot := defaultBot(t, e, tok)
	node := adminNodeUp(t, e, tok, "vps", nil)
	ctx := context.Background()
	task, err := e.st.CreateTask(ctx, contracts.Task{UserID: uid, ID: "task-rt-1", NodeID: node.id, BotID: bot,
		Status: contracts.TaskRunning, Title: "t", Origin: contracts.OriginUser})
	if err != nil {
		t.Fatal(err)
	}
	scoped := (&server{signer: newTokenSigner(testSecret)}).mintScopedLLMToken(llmClaims{
		User: uid, Node: node.id, Task: task.ID, Secret: "k1", Exp: time.Now().Add(time.Hour).Unix()})
	call := func(method, path, token string, body any) (int, map[string]any) {
		code, raw := e.doRaw(method, path, token, body, nil)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return code, m
	}

	if code, _ := call("GET", "/api/node/routines", "", nil); code != 401 {
		t.Fatalf("no token = %d", code)
	}
	if code, _ := call("GET", "/api/node/routines", tok, nil); code != 401 {
		t.Fatalf("session token = %d", code)
	}

	// create: always disabled, made by the bot, with a system line
	code, m := call("POST", "/api/node/routines", scoped, map[string]any{
		"name": "Watch prices", "instruction": "Check the price page", "enabled": true,
		"schedules": []map[string]any{{"cron": "0 */6 * * *"}}})
	e.expectStatus(201, "", code, m, "node create")
	m, _ = m["routine"].(map[string]any)
	if m["enabled"] != false || m["created_by"] != "bot" || m["bot_id"] != bot || m["next_run_at"] != nil {
		t.Fatalf("node routine = %v", m)
	}
	id := m["id"].(string)
	rs := e.st.(contracts.RoutineStore)
	stored, err := rs.GetRoutine(ctx, uid, id)
	if err != nil || stored.CreatedTaskID != task.ID || stored.Enabled {
		t.Fatalf("stored = %+v %v", stored, err)
	}
	if len(fo.lines) != 1 {
		t.Fatalf("system lines = %d", len(fo.lines))
	}
	meta := fo.lines[0]
	if meta["type"] != "routine_created" || meta["line"] != "routine_created" || meta["routine_id"] != id || meta["created_by"] != "bot" || meta["enabled"] != false || meta["bot_id"] != bot {
		t.Fatalf("meta = %v", meta)
	}
	if !strings.Contains(fo.texts[0], "created a routine “Watch prices”") {
		t.Fatalf("line text = %q", fo.texts[0])
	}

	code, m = call("GET", "/api/node/routines", scoped, nil)
	if code != 200 || len(m["routines"].([]any)) != 1 {
		t.Fatalf("node list = %d %v", code, m)
	}
	// patch: cannot enable; may rename
	if code, m = call("PATCH", "/api/node/routines/"+id, scoped, map[string]any{"enabled": true}); code != 403 {
		t.Fatalf("enable = %d %v", code, m)
	}
	if code, m = call("PATCH", "/api/node/routines/"+id, scoped, map[string]any{"name": "Watch prices v2"}); code != 200 || m["routine"].(map[string]any)["name"] != "Watch prices v2" {
		t.Fatalf("rename = %d %v", code, m)
	}
	// a user-made routine of the same bot is not the bot's to change
	mine := newRoutine(t, e, tok, bot, nil)
	if code, _ = call("PATCH", "/api/node/routines/"+mine["id"].(string), scoped, map[string]any{"name": "hijack"}); code != 404 {
		t.Fatalf("patch user routine = %d", code)
	}
	if code, _ = call("PATCH", "/api/node/routines/nope", scoped, map[string]any{"name": "x"}); code != 404 {
		t.Fatalf("patch unknown = %d", code)
	}
	// a finished task no longer works
	done := contracts.TaskDone
	_, _ = e.st.UpdateTask(ctx, uid, task.ID, contracts.TaskPatch{Status: &done})
	if code, _ = call("GET", "/api/node/routines", scoped, nil); code != 403 {
		t.Fatalf("finished task = %d", code)
	}
}

// ---- move to routine ----

func TestE2E_Routines_MoveToRoutine(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	useFakeRoutineOrch(t, e)
	tok := e.user("rm@example.com")
	uid := userIDOf(t, e, tok)
	bot := defaultBot(t, e, tok)
	node := adminNodeUp(t, e, tok, "vps", scheduleCaps)
	const jid = "0123456789ab"
	srv := serveJobs(node, func(r wire.AgentAPIData) (int, any) {
		job := jobBody(jid, "Weekday digest", "0 8 * * 1-5", true)
		switch {
		case r.Method == "POST" && r.Path == "/api/jobs":
			return 200, job
		case r.Method == "GET" && r.Path == "/api/jobs/"+jid:
			job["job"].(map[string]any)["prompt"] = "Summarise the news"
			return 200, job
		case strings.HasSuffix(r.Path, "/pause"):
			return 200, jobBody(jid, "Weekday digest", "0 8 * * 1-5", false)
		}
		return 404, map[string]any{"error": "nope"}
	})
	code, m := e.do("POST", "/api/schedules", tok, map[string]any{"node_id": node.id, "name": "Weekday digest", "cron": "0 8 * * 1-5", "prompt": "Summarise the news"})
	e.expectStatus(201, "", code, m, "schedule")

	path := "/api/nodes/" + node.id + "/schedules/" + jid + "/move-to-routine"
	code, m = e.do("POST", path, tok, map[string]any{})
	e.expectStatus(201, "", code, m, "move")
	if m["name"] != "Weekday digest" || m["instruction"] != "Summarise the news" || m["enabled"] != true ||
		m["legacy_job_id"] != jid || m["bot_id"] != bot || m["created_by"] != "user" {
		t.Fatalf("moved = %v", m)
	}
	sch := m["schedules"].([]any)[0].(map[string]any)
	if sch["cron"] != "0 8 * * 1-5" {
		t.Fatalf("schedule = %v", sch)
	}
	rs := e.st.(contracts.RoutineStore)
	if r, _ := rs.GetRoutine(context.Background(), uid, m["id"].(string)); r.LegacyNodeID != node.id {
		t.Fatalf("legacy node = %q", r.LegacyNodeID)
	}
	paused := false
	for _, r := range srv.requests() {
		if strings.HasSuffix(r.Path, "/pause") {
			paused = true
		}
	}
	if !paused {
		t.Fatalf("job was not paused: %+v", srv.requests())
	}

	// unknown job, other user's node, offline node: nothing is created
	if code, _ = e.do("POST", "/api/nodes/"+node.id+"/schedules/ffffffffffff/move-to-routine", tok, map[string]any{}); code != 404 {
		t.Fatalf("unknown job = %d", code)
	}
	off, join := e.joinNode(tok, "sleeper")
	off.mustRegister(join)
	if err := e.st.ReplaceSchedules(context.Background(), uid, off.id, []contracts.Schedule{{ID: "offjob000000", UserID: uid, NodeID: off.id, Name: "x", Cron: "0 1 * * *", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	before, _ := rs.ListRoutines(context.Background(), uid, "")
	code, m = e.do("POST", "/api/nodes/"+off.id+"/schedules/offjob000000/move-to-routine", tok, map[string]any{})
	e.expectStatus(409, "node_offline", code, m, "offline")
	after, _ := rs.ListRoutines(context.Background(), uid, "")
	if len(after) != len(before) {
		t.Fatalf("offline move created a routine")
	}
	other := e.user("rm2@example.com")
	if code, _ = e.do("POST", path, other, map[string]any{}); code != 404 {
		t.Fatalf("other user = %d", code)
	}
}

// ---- usage ----

func TestE2E_Routines_Usage(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("ru@example.com")
	uid := userIDOf(t, e, tok)
	bot := defaultBot(t, e, tok)
	bu := e.st.(contracts.BotUsageStore)
	today := time.Now().UTC().Format("2006-01-02")
	old := time.Now().UTC().AddDate(0, 0, -30).Format("2006-01-02")
	ctx := context.Background()
	_, _ = bu.AddBotLLMUsage(ctx, uid, bot, today, 2, 100, 40)
	_, _ = bu.AddBotLLMUsage(ctx, uid, bot, today, 1, 10, 5)
	_, _ = bu.AddBotLLMUsage(ctx, uid, bot, old, 9, 9, 9)
	_, _ = bu.AddBotLLMUsage(ctx, uid, "someone-else", today, 50, 50, 50)

	code, m := e.do("GET", "/api/bots/"+bot+"/usage", tok, nil)
	e.expectStatus(200, "", code, m, "usage")
	tot := m["total"].(map[string]any)
	if tot["requests"] != float64(3) || tot["tokens_in"] != float64(110) || tot["tokens_out"] != float64(45) {
		t.Fatalf("total = %v", tot)
	}
	if d := m["days"].([]any); len(d) != 1 || d[0].(map[string]any)["day"] != today {
		t.Fatalf("days = %v", m["days"])
	}
	code, m = e.do("GET", "/api/bots/"+bot+"/usage?days=90", tok, nil)
	if code != 200 || m["total"].(map[string]any)["requests"] != float64(12) {
		t.Fatalf("90 days = %d %v", code, m)
	}
	for _, d := range []string{"0", "91", "x"} {
		if code, _ = e.do("GET", "/api/bots/"+bot+"/usage?days="+d, tok, nil); code != 400 {
			t.Fatalf("days=%s -> %d", d, code)
		}
	}
}

// ---- webhooks ----

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func hookPost(e *e2e, token string, body []byte, hdr map[string]string) (int, map[string]any) {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.ts.URL+"/hooks/"+token, bytes.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m
}

func TestE2E_Hooks(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	fo := useFakeRoutineOrch(t, e)
	tok := e.user("rh@example.com")
	bot := defaultBot(t, e, tok)
	rt := newRoutine(t, e, tok, bot, nil)
	rid := rt["id"].(string)

	code, m := e.do("POST", "/api/routines/"+rid+"/triggers", tok, map[string]any{"name": "GitHub", "secret": "s3cret", "per_hour": 3})
	e.expectStatus(201, "", code, m, "create trigger")
	token := m["token"].(string)
	trig := m["trigger"].(map[string]any)
	if !strings.HasPrefix(token, "whk_") || len(token) < 40 || !strings.HasSuffix(m["url"].(string), "/hooks/"+token) ||
		trig["has_secret"] != true || trig["token_hint"] != token[len(token)-4:] || trig["per_hour"] != float64(3) {
		t.Fatalf("created = %v", m)
	}
	if _, has := trig["secret"]; has {
		t.Fatal("secret leaked")
	}
	tid := trig["id"].(string)
	// the secret is sealed at rest
	rs := e.st.(contracts.RoutineStore)
	stored, err := rs.TriggerByTokenHash(context.Background(), hashToken(token))
	if err != nil || stored.Secret == "s3cret" || stored.TokenHash == token {
		t.Fatalf("stored trigger = %+v %v", stored, err)
	}

	body := []byte(`{"event":"push","n":1}`)
	good := map[string]string{"X-Synus-Signature": sign("s3cret", body), "X-Synus-Delivery": "d-1"}

	if code, _ = hookPost(e, "whk_unknown_token_value", body, nil); code != 404 {
		t.Fatalf("unknown token = %d", code)
	}
	// bad / missing signature -> 401, no run
	if code, _ = hookPost(e, token, body, map[string]string{"X-Synus-Signature": sign("wrong", body)}); code != 401 {
		t.Fatalf("bad sig = %d", code)
	}
	if code, _ = hookPost(e, token, body, nil); code != 401 {
		t.Fatalf("no sig = %d", code)
	}
	if fo.runCount() != 0 {
		t.Fatal("run started without a valid signature")
	}
	// good signature (also via the GitHub header)
	code, m = hookPost(e, token, body, good)
	if code != 202 || m["status"] != "accepted" || m["run_id"] == "" {
		t.Fatalf("good = %d %v", code, m)
	}
	if fo.runCount() != 1 || fo.runs[0].Kind != "trigger" || fo.runs[0].TriggerID != tid || fo.runs[0].Payload != string(body) {
		t.Fatalf("runs = %+v", fo.runs)
	}
	// replay of the same delivery id -> duplicate, still one run
	code, m = hookPost(e, token, body, good)
	if code != 200 || m["status"] != "duplicate" || fo.runCount() != 1 {
		t.Fatalf("replay = %d %v runs=%d", code, m, fo.runCount())
	}
	// same body without a delivery id: keyed by body hash
	sig := map[string]string{"X-Hub-Signature-256": sign("s3cret", body)}
	code, m = hookPost(e, token, body, sig)
	if code != 202 {
		t.Fatalf("first by body = %d %v", code, m)
	}
	code, m = hookPost(e, token, body, sig)
	if code != 200 || m["status"] != "duplicate" || fo.runCount() != 2 {
		t.Fatalf("same body = %d %v runs=%d", code, m, fo.runCount())
	}
	// per-hour cap (3): the third accepted event is the last
	b3 := []byte(`{"n":3}`)
	if code, _ = hookPost(e, token, b3, map[string]string{"X-Synus-Signature": sign("s3cret", b3)}); code != 202 {
		t.Fatalf("third = %d", code)
	}
	b4 := []byte(`{"n":4}`)
	if code, _ = hookPost(e, token, b4, map[string]string{"X-Synus-Signature": sign("s3cret", b4)}); code != 429 {
		t.Fatalf("over cap = %d", code)
	}
	// body too large
	big := bytes.Repeat([]byte("a"), 64<<10+1)
	if code, _ = hookPost(e, token, big, map[string]string{"X-Synus-Signature": sign("s3cret", big)}); code != 413 {
		t.Fatalf("big = %d", code)
	}

	// events log + last fired
	code, m = e.do("GET", "/api/triggers/"+tid+"/events", tok, nil)
	e.expectStatus(200, "", code, m, "events")
	seen := map[string]int{}
	for _, ev := range m["events"].([]any) {
		seen[ev.(map[string]any)["status"].(string)]++
	}
	if seen["accepted"] != 3 || seen["bad_signature"] != 2 || seen["rate_limited"] != 1 {
		t.Fatalf("events = %v", seen)
	}
	code, m = e.do("GET", "/api/routines/"+rid+"/triggers", tok, nil)
	if l := m["triggers"].([]any); code != 200 || len(l) != 1 || l[0].(map[string]any)["last_fired_at"] == nil {
		t.Fatalf("triggers = %d %v", code, m)
	}

	// disabled trigger -> 409; other users cannot touch it
	other := e.user("rh2@example.com")
	if code, _ = e.do("PATCH", "/api/triggers/"+tid, other, map[string]any{"enabled": false}); code != 404 {
		t.Fatalf("other patch = %d", code)
	}
	if code, _ = e.do("GET", "/api/triggers/"+tid+"/events", other, nil); code != 404 {
		t.Fatalf("other events = %d", code)
	}
	if code, m = e.do("PATCH", "/api/triggers/"+tid, tok, map[string]any{"enabled": false}); code != 200 {
		t.Fatalf("disable = %d %v", code, m)
	}
	b5 := []byte(`{"n":5}`)
	if code, _ = hookPost(e, token, b5, map[string]string{"X-Synus-Signature": sign("s3cret", b5)}); code != 409 {
		t.Fatalf("disabled = %d", code)
	}
	// delete: the URL stops working
	if code, _ = e.do("DELETE", "/api/triggers/"+tid, tok, nil); code != 204 {
		t.Fatalf("delete = %d", code)
	}
	if code, _ = hookPost(e, token, b5, nil); code != 404 {
		t.Fatalf("deleted = %d", code)
	}
}

func TestE2E_Hooks_NoSecretAndDisabledRoutine(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	fo := useFakeRoutineOrch(t, e)
	tok := e.user("rh3@example.com")
	bot := defaultBot(t, e, tok)
	rid := newRoutine(t, e, tok, bot, nil)["id"].(string)
	code, m := e.do("POST", "/api/routines/"+rid+"/triggers", tok, map[string]any{})
	e.expectStatus(201, "", code, m, "trigger")
	token := m["token"].(string)
	if m["trigger"].(map[string]any)["name"] != "Webhook" {
		t.Fatalf("default name = %v", m)
	}
	if code, _ = hookPost(e, token, []byte(`hello`), nil); code != 202 { // plain text body, no secret
		t.Fatalf("no secret = %d", code)
	}
	e.do("PATCH", "/api/routines/"+rid, tok, map[string]any{"enabled": false})
	if code, _ = hookPost(e, token, []byte(`hello again`), nil); code != 409 {
		t.Fatalf("routine disabled = %d", code)
	}
	if fo.runCount() != 1 {
		t.Fatalf("runs = %d", fo.runCount())
	}
	// invalid trigger input
	for _, b := range []map[string]any{{"per_hour": 0}, {"per_hour": 601}, {"secret": strings.Repeat("s", 201)}, {"name": strings.Repeat("n", 81)}} {
		if code, _ = e.do("POST", "/api/routines/"+rid+"/triggers", tok, b); code != 400 {
			t.Fatalf("%v -> %d", b, code)
		}
	}
}

// The routine "quiet" option round-trips (default on), and a webhook trigger's per_hour can be changed later.
func TestE2E_Routines_QuietAndTriggerRate(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	useFakeRoutineOrch(t, e)
	tok := e.user("rq@example.com")
	bot := defaultBot(t, e, tok)

	rt := newRoutine(t, e, tok, bot, nil)
	rid := rt["id"].(string)
	if rt["quiet"] != true {
		t.Fatalf("default quiet = %v", rt["quiet"])
	}
	code, m := e.do("PATCH", "/api/routines/"+rid, tok, map[string]any{"quiet": false})
	e.expectStatus(200, "", code, m, "patch quiet")
	if m["quiet"] != false {
		t.Fatalf("patched quiet = %v", m["quiet"])
	}
	code, m = e.do("GET", "/api/routines/"+rid, tok, nil)
	e.expectStatus(200, "", code, m, "get routine")
	if m["quiet"] != false {
		t.Fatalf("stored quiet = %v", m["quiet"])
	}
	off := newRoutine(t, e, tok, bot, map[string]any{"name": "Always", "quiet": false})
	if off["quiet"] != false {
		t.Fatalf("created quiet = %v", off["quiet"])
	}

	code, m = e.do("POST", "/api/routines/"+rid+"/triggers", tok, map[string]any{"name": "GH", "per_hour": 3})
	e.expectStatus(201, "", code, m, "create trigger")
	tid := m["trigger"].(map[string]any)["id"].(string)
	code, m = e.do("PATCH", "/api/triggers/"+tid, tok, map[string]any{"per_hour": 120})
	e.expectStatus(200, "", code, m, "patch per_hour")
	if m["trigger"].(map[string]any)["per_hour"] != float64(120) {
		t.Fatalf("per_hour = %v", m)
	}
	code, m = e.do("GET", "/api/routines/"+rid+"/triggers", tok, nil)
	e.expectStatus(200, "", code, m, "list triggers")
	if l := m["triggers"].([]any); len(l) != 1 || l[0].(map[string]any)["per_hour"] != float64(120) {
		t.Fatalf("stored per_hour = %v", m)
	}
}
