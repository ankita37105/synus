package httpapi

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// memTestEmbedder is a 384-dim bag-of-words embedder (the hub's local embedder shape).
type memTestEmbedder struct{}

func (memTestEmbedder) Dim() int { return 384 }

func (memTestEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, 384)
		for _, w := range strings.Fields(strings.ToLower(t)) {
			h := fnv.New32a()
			h.Write([]byte(strings.Trim(w, ".,!?\"")))
			v[h.Sum32()%384]++
		}
		var n float64
		for _, x := range v {
			n += float64(x * x)
		}
		if n == 0 {
			v[0], n = 1, 1
		}
		for j := range v {
			v[j] = float32(float64(v[j]) / math.Sqrt(n))
		}
		out[i] = v
	}
	return out, nil
}

func TestMemoryRoutes_NodeAndUser(t *testing.T) {
	e := newLLMEnv(t, func(d *Deps) { d.Embedder = memTestEmbedder{} })
	ctx := context.Background()
	tok := e.user("mem-owner@example.com")
	uid := userIDOf(t, e.e2e, tok)
	n, readyTok := e.readyNode(tok, "alpha", 5)
	_ = readyTok
	_, lt := e.nodeTokens(n)

	// A run on the node: say something, take the run.
	th := e.newThread(tok, map[string]any{"title": "billing"})
	task := e.say(tok, th, map[string]any{"content": "move billing to the new db", "node_id": n.id})
	taskID := task["id"].(string)
	n.ack(n.expect(wire.FrameRun), true, "")
	// The ack moves the task to running asynchronously; queued tasks are refused.
	eventually(t, "task running", func() bool {
		tk, err := e.st.GetTask(context.Background(), userIDOf(t, e.e2e, tok), taskID)
		return err == nil && tk.Status == contracts.TaskRunning
	})

	post := func(path, token string, hdr map[string]string, body any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		code, raw := e.call("POST", path, token, hdr, string(b))
		var m map[string]any
		_ = json.Unmarshal([]byte(raw), &m)
		return code, m
	}
	get := func(path, token string, hdr map[string]string) (int, map[string]any) {
		t.Helper()
		code, raw := e.call("GET", path, token, hdr, "")
		var m map[string]any
		_ = json.Unmarshal([]byte(raw), &m)
		return code, m
	}

	// Auth: no token, the node token, a forged token are refused.
	add := map[string]any{"text": "Billing uses Postgres 16 on alpha.", "kind": "fact", "tags": []string{"db"}, "agent": "db-helper"}
	if code, _ := post("/api/node/memory/add", "", nil, add); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := post("/api/node/memory/add", n.token, nil, add); code != 401 {
		t.Fatalf("node token must not work (the agent never holds it): %d", code)
	}
	if code, _ := post("/api/node/memory/add", lt+"x", nil, add); code != 401 {
		t.Fatalf("tampered token: %d", code)
	}
	// A task of another node / unknown task is refused.
	if code, m := post("/api/node/memory/add", lt, map[string]string{"X-Synus-Task-Id": "nope"}, add); code != 403 {
		t.Fatalf("foreign task: %d %v", code, m)
	}

	// The node's LLM token + its task: provenance comes from the token.
	code, m := post("/api/node/memory/add", lt, map[string]string{"X-Synus-Task-Id": taskID}, add)
	if code != 201 || m["id"] == "" {
		t.Fatalf("add: %d %v", code, m)
	}
	memID := m["id"].(string)
	if code, m := post("/api/node/memory/add", lt, nil, map[string]any{"text": "x", "kind": "gossip"}); code != 400 {
		t.Fatalf("bad kind: %d %v", code, m)
	}

	// The per-run scoped token works too (user, node, task from its claims).
	scoped := (&server{signer: newTokenSigner(testSecret)}).mintScopedLLMToken(llmClaims{
		User: uid, Node: n.id, Task: taskID, Secret: "k1", Exp: time.Now().Add(time.Hour).Unix()})
	code, m = post("/api/node/memory/search", scoped, nil, map[string]any{"query": "which postgres does billing use", "k": 5})
	if code != 200 {
		t.Fatalf("search: %d %v", code, m)
	}
	mems, _ := m["memories"].([]any)
	if len(mems) == 0 {
		t.Fatalf("search found nothing: %v", m)
	}
	hit := mems[0].(map[string]any)
	if hit["id"] != memID || hit["node"] != "alpha" || hit["task_id"] != taskID || hit["kind"] != "fact" {
		t.Fatalf("hit: %v", hit)
	}
	if code, _ := post("/api/node/memory/search", scoped, nil, map[string]any{"query": " "}); code != 400 {
		t.Fatalf("empty query: %d", code)
	}

	// Notes: the run's board is its root task (no mission); any id of the run maps to it.
	if code, m := get("/api/node/notes/current", lt, nil); code != 400 {
		t.Fatalf("notes without a task: %d %v", code, m)
	}
	if code, m := post("/api/node/notes/"+taskID, scoped, nil, map[string]any{"text": "schema migrated", "author": "helper-1"}); code != 201 {
		t.Fatalf("add note: %d %v", code, m)
	}
	code, m = get("/api/node/notes/current", scoped, nil)
	if code != 200 || m["board"] != taskID || len(m["notes"].([]any)) != 1 {
		t.Fatalf("read notes: %d %v", code, m)
	}
	if code, _ := get("/api/node/notes/someone-elses-board", scoped, nil); code != 403 {
		t.Fatalf("foreign board: %d", code)
	}

	// User API: owner sees the memory with names; another user sees nothing.
	tokB := e.user("mem-other@example.com")
	code, um := e.do("GET", "/api/memory?q=postgres", tok, nil)
	if code != 200 || len(um["memories"].([]any)) == 0 {
		t.Fatalf("user search: %d %v", code, um)
	}
	row := um["memories"].([]any)[0].(map[string]any)
	if row["node_name"] != "alpha" || row["thread_id"] != th || row["agent_id"] != "db-helper" {
		t.Fatalf("user row: %v", row)
	}
	if code, um := e.do("GET", "/api/memory?server="+n.id, tok, nil); code != 200 || len(um["memories"].([]any)) != 1 {
		t.Fatalf("browse by server: %d %v", code, um)
	}
	if code, um := e.do("GET", "/api/memory?q=postgres", tokB, nil); code != 200 || len(um["memories"].([]any)) != 0 {
		t.Fatalf("other user search: %d %v", code, um)
	}
	if code, nm := e.do("GET", "/api/notes/"+taskID, tok, nil); code != 200 || len(nm["notes"].([]any)) != 1 {
		t.Fatalf("user notes: %d %v", code, nm)
	}
	if code, _ := e.do("GET", "/api/notes/"+taskID, tokB, nil); code != 404 {
		t.Fatalf("other user's board: %d", code)
	}
	if code, nm := e.do("POST", "/api/notes/"+taskID, tok, map[string]any{"text": "please also check backups"}); code != 201 {
		t.Fatalf("user note: %d %v", code, nm)
	}
	if code, gm := e.do("GET", "/api/memory/graph?entity=", tok, nil); code != 400 {
		t.Fatalf("graph without entity: %d %v", code, gm)
	}
	if code, em := e.do("GET", "/api/memory/entities", tok, nil); code != 200 || em["entities"] == nil {
		t.Fatalf("entities: %d %v", code, em)
	}

	// The task summary of a run that used tools becomes a shared memory (linkhub hook).
	n.event(taskID, "step", map[string]any{"step_id": "s1", "title": "psql", "state": "done", "tool": "terminal"})
	n.event(taskID, "task_summary", map[string]any{"summary": "Moved billing from MySQL to Postgres 16; backups verified."})
	eventually(t, "task summary saved as memory", func() bool {
		_, um := e.do("GET", "/api/memory?kind=result", tok, nil)
		l, _ := um["memories"].([]any)
		return len(l) == 1 && l[0].(map[string]any)["source"] == "task_summary" && l[0].(map[string]any)["task_id"] == taskID
	})

	// A run that finished long ago cannot use its token any more.
	old := time.Now().Add(-time.Hour)
	done := contracts.TaskDone
	if _, err := e.st.UpdateTask(ctx, uid, taskID, contracts.TaskPatch{Status: &done, FinishedAt: &old}); err != nil {
		t.Fatal(err)
	}
	if code, m := post("/api/node/memory/add", scoped, nil, add); code != 403 {
		t.Fatalf("finished task: %d %v", code, m)
	}

	// Delete is owner-scoped.
	if code, _ := e.do("DELETE", "/api/memory/"+memID, tokB, nil); code != 404 {
		t.Fatalf("other user delete: %d", code)
	}
	if code, _ := e.do("DELETE", "/api/memory/"+memID, tok, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
}
