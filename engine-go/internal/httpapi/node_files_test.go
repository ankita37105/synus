package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func (e *e2e) nodeUpload(token, taskID, name string, content []byte) (int, map[string]any) {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if taskID != "" {
		_ = mw.WriteField("task_id", taskID)
	}
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(content)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/node/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	return e.send(req)
}

func (e *e2e) nodeDownload(token, id string) (int, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+"/api/node/files/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (e *e2e) send(req *http.Request) (int, map[string]any) {
	e.t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m
}

func TestNodeFiles(t *testing.T) {
	e := cloudE2E(t, nil, 1000)
	tokA := e.user("a@example.com")
	tokB := e.user("b@example.com")
	nodeA, joinA := e.joinNode(tokA, "a-vps")
	nodeA.mustRegister(joinA)
	nodeA2, joinA2 := e.joinNode(tokA, "a-vps-2")
	nodeA2.mustRegister(joinA2)
	nodeB, joinB := e.joinNode(tokB, "b-vps")
	nodeB.mustRegister(joinB)
	nodeA.connect()
	eventually(t, "online", func() bool { return nodeStatusOf(e, tokA, nodeA.id) == "online" })

	thread := e.newThread(tokA, map[string]any{"title": "t", "node_id": nodeA.id})
	mk := func(tok, thread, node string) string {
		tk, err := e.st.CreateTask(context.Background(), contracts.Task{
			UserID: userIDOf(t, e, tok), ThreadID: thread, NodeID: node, Status: contracts.TaskRunning, Title: "work",
		})
		if err != nil {
			t.Fatal(err)
		}
		return tk.ID
	}
	task := mk(tokA, thread, nodeA.id)
	sibling := mk(tokA, thread, nodeA2.id)

	if code, _ := e.nodeUpload("bogus", task, "r.txt", []byte("x")); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	if code, _ := e.nodeUpload(nodeA.token, "", "r.txt", []byte("x")); code != 400 {
		t.Fatalf("missing task_id: %d", code)
	}
	// Cross-node (same owner) and cross-user uploads are rejected.
	if code, _ := e.nodeUpload(nodeA.token, sibling, "r.txt", []byte("x")); code != 404 {
		t.Fatalf("sibling node task: %d", code)
	}
	if code, _ := e.nodeUpload(nodeB.token, task, "r.txt", []byte("x")); code != 404 {
		t.Fatalf("foreign user's node: %d", code)
	}
	// Quota is enforced (1000 bytes).
	if code, m := e.nodeUpload(nodeA.token, task, "big.bin", make([]byte, 2000)); code != 413 || m["error"].(map[string]any)["code"] != "quota_exceeded" {
		t.Fatalf("quota: %d %v", code, m)
	}

	code, m := e.nodeUpload(nodeA.token, task, "report.txt", []byte("hello from the vps"))
	e.expectStatus(201, "", code, m, "node upload")
	f := m["file"].(map[string]any)
	id := f["id"].(string)
	if f["task_id"] != task || f["thread_id"] != thread || f["name"] != "report.txt" {
		t.Fatalf("file meta: %v", f)
	}

	// The node announces it; the thread gets the usual file event.
	nodeA.event(task, "file", map[string]any{"task_id": task, "file_id": id})
	eventually(t, "file event in the thread", func() bool {
		for _, x := range e.events(tokA) {
			if x.Kind == "file" && x.Payload["task_id"] == task {
				ff := x.Payload["file"].(map[string]any)
				return ff["id"] == id && x.ThreadID == thread
			}
		}
		return false
	})
	// The owner downloads it through the normal route (preview panel path).
	if code, _, b := e.download(tokA, id); code != 200 || string(b) != "hello from the vps" {
		t.Fatalf("owner download: %d %q", code, b)
	}
	// The node can read its own task's file; another node and user cannot.
	if code, b := e.nodeDownload(nodeA.token, id); code != 200 || string(b) != "hello from the vps" {
		t.Fatalf("node download: %d %q", code, b)
	}
	if code, _ := e.nodeDownload(nodeA2.token, id); code != 404 {
		t.Fatalf("sibling node download: %d", code)
	}
	if code, _ := e.nodeDownload(nodeB.token, id); code != 404 {
		t.Fatalf("foreign node download: %d", code)
	}

	// A file event naming a file of another task or an unknown id is dropped.
	e.nodeUpload(nodeA2.token, sibling, "s.txt", []byte("s"))
	before := len(e.events(tokA))
	nodeA.event(task, "file", map[string]any{"task_id": task, "file_id": "nope"})
	nodeA.event(task, "file", map[string]any{"task_id": sibling, "file_id": id})
	nodeA.event(task, "task_update", map[string]any{"id": task, "status": "done"}) // barrier
	eventually(t, "barrier", func() bool {
		g, _ := e.st.GetTask(context.Background(), userIDOf(t, e, tokA), task)
		return g.Status == contracts.TaskDone
	})
	for _, x := range e.events(tokA)[before:] {
		if x.Kind == "file" {
			t.Fatalf("forged file event relayed: %+v", x)
		}
	}
}
