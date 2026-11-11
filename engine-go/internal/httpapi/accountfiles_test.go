package httpapi

import (
	"context"
	"errors"
	"testing"

	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/store"
)

type failFiles struct{ files.Store }

func (failFiles) DeleteUser(context.Context, string) error { return errors.New("disk on fire") }

func newFilesHarness(t *testing.T, fs files.Store) *acctHarness {
	t.Helper()
	dir := t.TempDir()
	st, err := store.New(dir, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &acctHarness{t: t, st: st, dir: dir,
		h: New(Deps{Store: st, TokenSecret: testSecret, AdminEmails: []string{}, Files: fs})}
}

func TestDeleteAccountDeletesFiles(t *testing.T) {
	ctx := context.Background()
	fs := files.NewFS(t.TempDir())
	a := newFilesHarness(t, fs)
	tok := a.register("f@example.com")
	keep := a.register("k@example.com")
	uid, keepUID := a.uid(tok), a.uid(keep)
	if _, err := fs.Put(ctx, files.File{UserID: uid, Name: "a.txt", Mime: "text/plain"}, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Put(ctx, files.File{UserID: keepUID, Name: "b.txt", Mime: "text/plain"}, []byte("y")); err != nil {
		t.Fatal(err)
	}
	a.expect(a.call("DELETE", "/api/account", tok, map[string]any{"password": "correct-horse"}), 204, "", "delete account")
	if l, _ := fs.List(ctx, uid, ""); len(l) != 0 {
		t.Errorf("files survive account deletion: %v", l)
	}
	if l, _ := fs.List(ctx, keepUID, ""); len(l) != 1 {
		t.Errorf("other user's files affected: %v", l)
	}
}

func TestDeleteAccountFailsWhenFilesCannotBeDeleted(t *testing.T) {
	a := newFilesHarness(t, failFiles{files.NewFS(t.TempDir())})
	tok := a.register("f@example.com")
	a.expect(a.call("DELETE", "/api/account", tok, map[string]any{"password": "correct-horse"}), 500, "", "files delete fails")
	// The account must still exist (only sessions were revoked), so retry is possible.
	if _, _, err := a.st.UserByEmail(context.Background(), "f@example.com"); err != nil {
		t.Errorf("user row removed despite failure: %v", err)
	}
}
