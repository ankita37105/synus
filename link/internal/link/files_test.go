package link

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeFileHub struct {
	srv      *httptest.Server
	mu       sync.Mutex
	uploads  map[string][]byte // file id -> content
	tasks    []string
	names    []string
	files    map[string][]byte // downloadable
	authSeen []string
}

func newFakeFileHub(t *testing.T) *fakeFileHub {
	t.Helper()
	f := &fakeFileHub{uploads: map[string][]byte{}, files: map[string][]byte{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/node/files", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad", 400)
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "no file", 400)
			return
		}
		defer file.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(file)
		id := fmt.Sprintf("file-%d", len(f.uploads)+1)
		f.uploads[id] = b.Bytes()
		f.tasks = append(f.tasks, r.FormValue("task_id"))
		f.names = append(f.names, hdr.Filename)
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(map[string]any{"file": map[string]any{"id": id}})
	})
	mux.HandleFunc("GET /api/node/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", 401)
			return
		}
		b, ok := f.files[r.PathValue("id")]
		if !ok {
			http.Error(w, "nope", 404)
			return
		}
		_, _ = w.Write(b)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func fileHandler(t *testing.T, hub *fakeFileHub) (*Handler, *capSender, string) {
	t.Helper()
	h, s := diagHandler()
	root := t.TempDir()
	h.SetFiles(FileConfig{HubURL: hub.srv.URL, NodeToken: "tok", OutboxRoot: root, MaxUpload: 1024, MaxDownload: 1024, Poll: 20 * time.Millisecond})
	return h, s, root
}

func (c *capSender) fileEvents() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []map[string]any
	for _, f := range c.frames {
		if f["_type"] == TypeEvent && f["kind"] == KindFile {
			out = append(out, f)
		}
	}
	return out
}

func TestFileCapAdvertised(t *testing.T) {
	found := false
	for _, c := range fileCaps() {
		found = found || c == CapFiles
	}
	if !found {
		t.Fatal("caps must include files")
	}
}

func TestPrepareAttachmentsDownloadsAndEnforcesCap(t *testing.T) {
	hub := newFakeFileHub(t)
	hub.files["a1"] = []byte("hello")
	hub.files["a2"] = []byte("again")
	hub.files["big"] = bytes.Repeat([]byte("x"), 4000)
	h, _, _ := fileHandler(t, hub)
	dir := filepath.Join(t.TempDir(), "proj")
	d := RunData{TaskID: "t1", Attachments: []RunAttachment{
		{FileID: "a1", Name: "../../etc/report.txt", Size: 5},
		{FileID: "a2", Name: "report.txt", Size: 5},
		{FileID: "big", Name: "big.bin", Size: 0}, // lying size: the stream cap catches it
		{FileID: "huge", Name: "huge.bin", Size: 5000},
		{FileID: "missing", Name: "gone.txt", Size: 1},
	}}
	paths, err := h.prepareAttachments(context.Background(), d, dir)
	if len(paths) != 2 {
		t.Fatalf("paths=%v err=%v", paths, err)
	}
	if filepath.Dir(paths[0]) != dir || filepath.Base(paths[0]) != "report.txt" || filepath.Base(paths[1]) != "report (1).txt" {
		t.Fatalf("names: %v", paths)
	}
	if b, _ := os.ReadFile(paths[0]); string(b) != "hello" {
		t.Fatalf("content %q", b)
	}
	if err == nil || !strings.Contains(err.Error(), "huge.bin") || !strings.Contains(err.Error(), "big.bin") || !strings.Contains(err.Error(), "gone.txt") {
		t.Fatalf("err should name every failure: %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".synus-dl-*"))
	if len(left) != 0 {
		t.Fatalf("partial files left: %v", left)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("dir should hold only the 2 good files: %v", entries)
	}
}

func TestPrepareAttachmentsNoneAndUnconfigured(t *testing.T) {
	h, _ := diagHandler()
	if p, err := h.prepareAttachments(context.Background(), RunData{}, t.TempDir()); p != nil || err != nil {
		t.Fatal("no attachments is a no-op")
	}
	if _, err := h.prepareAttachments(context.Background(), RunData{Attachments: []RunAttachment{{FileID: "x", Name: "x"}}}, t.TempDir()); err == nil {
		t.Fatal("unconfigured handler must report an error")
	}
}

func TestOutboxUploadEmitsFileEvent(t *testing.T) {
	hub := newFakeFileHub(t)
	h, s, root := fileHandler(t, hub)
	dir := filepath.Join(root, "task-9")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "report.md"), "# done")
	writeFile(t, filepath.Join(dir, ".hidden"), "secret")
	writeFile(t, filepath.Join(dir, "huge.bin"), strings.Repeat("x", 2000))
	_ = os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	old := time.Now().Add(-5 * time.Second)
	for _, n := range []string{"report.md", "huge.bin"} {
		_ = os.Chtimes(filepath.Join(dir, n), old, old)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.watchOutbox(ctx, "task-9"); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(s.fileEvents()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done

	evs := s.fileEvents()
	if len(evs) != 1 {
		t.Fatalf("want exactly 1 file event, got %v", evs)
	}
	p, _ := evs[0]["payload"].(map[string]any)
	if evs[0]["task_id"] != "task-9" || p["file_id"] != "file-1" || p["task_id"] != "task-9" {
		t.Fatalf("event: %v", evs[0])
	}
	if hub.tasks[0] != "task-9" || hub.names[0] != "report.md" || string(hub.uploads["file-1"]) != "# done" || hub.authSeen[0] != "Bearer tok" {
		t.Fatalf("upload: tasks=%v names=%v", hub.tasks, hub.names)
	}
	// Moved aside, not re-sent; the oversize file was refused and never uploaded.
	if _, err := os.Stat(filepath.Join(dir, "report.md")); err == nil {
		t.Fatal("sent file should be moved aside")
	}
	if _, err := os.Stat(filepath.Join(dir, ".sent", "report.md")); err != nil {
		t.Fatal("sent file should be in .sent")
	}
	if len(hub.uploads) != 1 {
		t.Fatalf("oversize or hidden file was uploaded: %v", hub.names)
	}
}

func TestOutboxWaitsForFileToSettleAndFinalScanFlushes(t *testing.T) {
	hub := newFakeFileHub(t)
	h, _, root := fileHandler(t, hub)
	dir := filepath.Join(root, "t")
	_ = os.MkdirAll(dir, 0o755)
	writeFile(t, filepath.Join(dir, "fresh.txt"), "x")
	st := h.files()
	sent, _ := h.scanOutbox(context.Background(), st, "t", false)
	if len(sent) != 0 {
		t.Fatal("first scan must only observe the file")
	}
	sent, err := h.scanOutbox(context.Background(), st, "t", true)
	if err != nil || len(sent) != 1 || sent[0] != "fresh.txt" {
		t.Fatalf("final scan sends: %v %v", sent, err)
	}
}

func TestOutboxIgnoresSymlinks(t *testing.T) {
	hub := newFakeFileHub(t)
	h, _, root := fileHandler(t, hub)
	dir := filepath.Join(root, "t")
	_ = os.MkdirAll(dir, 0o755)
	target := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, target, "private")
	if err := os.Symlink(target, filepath.Join(dir, "link.txt")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	sent, _ := h.scanOutbox(context.Background(), h.files(), "t", true)
	if len(sent) != 0 || len(hub.uploads) != 0 {
		t.Fatalf("symlink was followed: %v", sent)
	}
}

func TestSendOutboxNeedsARunningTask(t *testing.T) {
	hub := newFakeFileHub(t)
	h, s, root := fileHandler(t, hub)
	if _, err := h.SendOutbox(context.Background(), "t1"); err == nil {
		t.Fatal("no task is running")
	}
	h.tasks["t1"] = &taskState{taskID: "t1"}
	dir, err := h.OutboxDir("")
	if err != nil || dir != filepath.Join(root, "t1") {
		t.Fatalf("dir=%q err=%v", dir, err)
	}
	_ = os.MkdirAll(dir, 0o755)
	writeFile(t, filepath.Join(dir, "a.txt"), "a")
	sent, err := h.SendOutbox(context.Background(), "t1")
	if err != nil || len(sent) != 1 || len(s.fileEvents()) != 1 {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestSafeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd": "passwd", `C:\x\y.txt`: "y.txt", ".bashrc": "bashrc",
		"": "attachment", "a\x00b.txt": "ab.txt", "..": "attachment",
	} {
		if got := safeFileName(in); got != want {
			t.Errorf("%q -> %q want %q", in, got, want)
		}
	}
}
