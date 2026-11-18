//go:build unix

package link

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// With the shared inbox (SYNUS_INBOX set) the per-task dir must keep the setgid bit, so the files
// the link writes there take the inbox's group (the agent's) instead of the link's own group.
// A plain chmod 0750 used to clear it and the agent could not read attachments (real VPS, 2026-11-18).
func TestPrepareAttachmentsKeepsInboxSetgid(t *testing.T) {
	hub := newFakeFileHub(t)
	hub.files["a1"] = []byte("PELICAN-42")
	h, _, _ := fileHandler(t, hub)
	root := t.TempDir()
	if err := os.Chmod(root, 0o750|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	t.Setenv(InboxEnv, root)
	dir := filepath.Join(root, "task1")
	paths, err := h.prepareAttachments(context.Background(), RunData{TaskID: "task1",
		Attachments: []RunAttachment{{FileID: "a1", Name: "notes.txt", Size: 10}}}, dir)
	if err != nil || len(paths) != 1 {
		t.Fatalf("paths=%v err=%v", paths, err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSetgid == 0 {
		t.Fatalf("task inbox dir lost setgid: %v", fi.Mode())
	}
	if pi, _ := os.Stat(paths[0]); pi.Mode().Perm()&0o040 == 0 {
		t.Fatalf("attachment not group-readable: %v", pi.Mode())
	}
}
