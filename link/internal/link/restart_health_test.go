package link

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

func TestWatchAgentHealthReportsUpAndDownQuickly(t *testing.T) {
	healthWatchEvery = 20 * time.Millisecond
	t.Cleanup(func() { healthWatchEvery = time.Second })
	var up atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok","pid":42}`))
	}))
	defer srv.Close()
	cs := &capSender{}
	h := &Handler{Base: context.Background(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Agent: &hermes.Client{BaseURL: srv.URL, Key: func() string { return "k" }}}
	h.sess = cs
	h.ResourcesFn = func() any { return resourcesPayload{AgentHealth: h.agentHealth()} }
	healthCache.reset()
	h.watchAgentHealth()
	time.Sleep(150 * time.Millisecond)
	up.Store(true)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cs.mu.Lock()
		n := len(cs.frames)
		cs.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if len(cs.frames) < 2 {
		t.Fatalf("want a down frame then an up frame, got %v", cs.frames)
	}
	if cs.frames[0]["agent_ok"] != false || cs.frames[len(cs.frames)-1]["agent_ok"] != true {
		t.Fatalf("frames: %v", cs.frames)
	}
}

func TestAttachmentDirSharedInbox(t *testing.T) {
	root := t.TempDir()
	t.Setenv(InboxEnv, root)
	d := RunData{TaskID: "t9"}
	if got := attachmentDir(d, "/home/synus/.synus"); got != filepath.Join(root, "t9") {
		t.Fatalf("got %s", got)
	}
	t.Setenv(InboxEnv, "")
	if got := attachmentDir(d, filepath.Join("/h", "synus", ".synus")); got != filepath.Join("/h", "synus", "synus", "inbox", "t9") {
		t.Fatalf("got %s", got)
	}
}

func TestPrepareAttachmentsSharedInboxModes(t *testing.T) {
	hub := newFakeFileHub(t)
	hub.files["a1"] = []byte("hi")
	h, _, _ := fileHandler(t, hub)
	root := t.TempDir()
	t.Setenv(InboxEnv, root)
	dir := filepath.Join(root, "t1")
	paths, err := h.prepareAttachments(context.Background(), RunData{TaskID: "t1", Attachments: []RunAttachment{{FileID: "a1", Name: "a.txt", Size: 2}}}, dir)
	if err != nil || len(paths) != 1 {
		t.Fatalf("paths=%v err=%v", paths, err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o750 && os.PathSeparator == '/' {
		t.Fatalf("dir mode %v", st.Mode())
	}
	if st, _ := os.Stat(paths[0]); st.Mode().Perm() != 0o640 && os.PathSeparator == '/' {
		t.Fatalf("file mode %v", st.Mode())
	}
}
