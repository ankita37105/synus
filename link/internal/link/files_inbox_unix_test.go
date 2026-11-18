//go:build unix

package link

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// With the shared inbox (SYNUS_INBOX set) the agent reads attachments as "other" inside the
// 2750 synus-link:synus root: the task dir must be 0755 and files 0644, and no setgid bit is set
// (the link unit's RestrictSUIDSGID=true refuses it with EPERM). Real VPS bugs, 2026-11-18.
func TestPrepareAttachmentsInboxReadableByAgent(t *testing.T) {
	hub := newFakeFileHub(t)
	hub.files["a1"] = []byte("PELICAN-42")
	h, _, _ := fileHandler(t, hub)
	root := t.TempDir()
	if err := os.Chmod(root, 0o750); err != nil {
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
	if fi.Mode().Perm() != 0o755 || fi.Mode()&(os.ModeSetgid|os.ModeSetuid) != 0 {
		t.Fatalf("task inbox dir mode %v, want 0755 without setgid", fi.Mode())
	}
	if pi, _ := os.Stat(paths[0]); pi.Mode().Perm() != 0o644 {
		t.Fatalf("attachment mode %v, want 0644", pi.Mode())
	}
}
