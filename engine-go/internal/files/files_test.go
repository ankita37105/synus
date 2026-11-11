package files

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFSRoundTripAndIsolation(t *testing.T) {
	ctx := context.Background()
	s := NewFS(t.TempDir())
	f, err := s.Put(ctx, File{UserID: "u1", Name: "../../etc/passwd", Mime: "text/plain", ThreadID: "th1", TaskID: "tk1"}, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "passwd" || f.Size != 5 || f.ID == "" || f.CreatedAt.IsZero() {
		t.Errorf("file = %+v", f)
	}
	got, data, err := s.Get(ctx, "u1", f.ID)
	if err != nil || string(data) != "hello" || got.ThreadID != "th1" || got.TaskID != "tk1" || got.Mime != "text/plain" {
		t.Fatalf("get: %v %+v %q", err, got, data)
	}
	// Tenant isolation: another user sees nothing and cannot delete.
	if _, _, err := s.Get(ctx, "u2", f.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-tenant get err = %v", err)
	}
	if err := s.Delete(ctx, "u2", f.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("cross-tenant delete err = %v", err)
	}
	if l, _ := s.List(ctx, "u2", ""); len(l) != 0 {
		t.Errorf("u2 list = %v", l)
	}
	if l, _ := s.List(ctx, "u1", "th1"); len(l) != 1 {
		t.Errorf("u1 thread list = %v", l)
	}
	if l, _ := s.List(ctx, "u1", "other"); len(l) != 0 {
		t.Errorf("other thread list = %v", l)
	}
	// Hostile ids never touch the file system outside the user dir.
	for _, id := range []string{"../u1/" + f.ID, "..", f.ID + ".json", "a/b", ""} {
		if _, _, err := s.Get(ctx, "u1", id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) err = %v", id, err)
		}
	}
	if _, _, err := s.Get(ctx, "../u1", f.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("hostile user id: %v", err)
	}
	if _, err := s.Put(ctx, File{UserID: "../x", Name: "a"}, []byte("x")); err == nil {
		t.Error("hostile user id accepted by Put")
	}
	if err := s.Delete(ctx, "u1", f.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(ctx, "u1", f.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get after delete: %v", err)
	}
	ents, _ := os.ReadDir(filepath.Join(s.root, "u1"))
	if len(ents) != 0 {
		t.Errorf("leftovers: %v", ents)
	}
}

func TestFSLimits(t *testing.T) {
	ctx := context.Background()
	s := NewFS(t.TempDir()).WithUserQuota(100)
	if _, err := s.Put(ctx, File{UserID: "u", Name: "big"}, make([]byte, MaxFileBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large err = %v", err)
	}
	if _, err := s.Put(ctx, File{UserID: "u", Name: "a"}, make([]byte, 60)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, File{UserID: "u", Name: "b"}, make([]byte, 50)); !errors.Is(err, ErrQuota) {
		t.Errorf("quota err = %v", err)
	}
	// Quota is per user.
	if _, err := s.Put(ctx, File{UserID: "v", Name: "b"}, make([]byte, 50)); err != nil {
		t.Errorf("other user: %v", err)
	}
	// Deleting frees quota.
	l, _ := s.List(ctx, "u", "")
	_ = s.Delete(ctx, "u", l[0].ID)
	if _, err := s.Put(ctx, File{UserID: "u", Name: "b"}, make([]byte, 50)); err != nil {
		t.Errorf("after delete: %v", err)
	}
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"report.pdf":        "report.pdf",
		"C:\\Users\\x\\a.b": "a.b",
		"a/b/c.txt":         "c.txt",
		"na\x00me\n.txt":    "na_me_.txt",
		"<script>.html":     "_script_.html",
		"...":               "file",
		"":                  "file",
		"  spaced name  ":   "spaced name",
		"héllo wörld.docx":  "héllo wörld.docx",
	}
	for in, want := range cases {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	if n := len([]rune(SanitizeName(string(bytes.Repeat([]byte("a"), 500))))); n != maxNameRunes {
		t.Errorf("long name len = %d", n)
	}
}

func TestFSDeleteUser(t *testing.T) {
	ctx := context.Background()
	s := NewFS(t.TempDir())
	if err := s.DeleteUser(ctx, "nobody"); err != nil {
		t.Fatalf("no files: %v", err)
	}
	f1, _ := s.Put(ctx, File{UserID: "u1", Name: "a", Mime: "text/plain"}, []byte("1"))
	f2, _ := s.Put(ctx, File{UserID: "u2", Name: "b", Mime: "text/plain"}, []byte("2"))
	if err := s.DeleteUser(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(ctx, "u1", f1.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("u1 file survives: %v", err)
	}
	if _, _, err := s.Get(ctx, "u2", f2.ID); err != nil {
		t.Errorf("u2 file lost: %v", err)
	}
	if err := s.DeleteUser(ctx, "../x"); err == nil {
		t.Error("invalid user id accepted")
	}
}
