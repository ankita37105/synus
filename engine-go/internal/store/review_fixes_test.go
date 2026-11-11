package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestSaveMessage_CannotHijackAnotherMessage(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "m@x.io")
	for _, id := range []string{"thA", "thB"} {
		if _, err := s.CreateThread(ctx, u.ID, contracts.Thread{ID: id, Title: id}); err != nil {
			t.Fatal(err)
		}
	}
	orig := contracts.Message{ID: "m1", ThreadID: "thA", Role: "assistant", Content: "mine", TaskID: "t1"}
	if err := s.SaveMessage(ctx, u.ID, orig); err != nil {
		t.Fatal(err)
	}
	for name, evil := range map[string]contracts.Message{
		"other thread": {ID: "m1", ThreadID: "thB", Role: "assistant", Content: "x", TaskID: "t1"},
		"other role":   {ID: "m1", ThreadID: "thA", Role: "user", Content: "x", TaskID: "t1"},
		"other task":   {ID: "m1", ThreadID: "thA", Role: "assistant", Content: "x", TaskID: "t2"},
	} {
		if err := s.SaveMessage(ctx, u.ID, evil); !errors.Is(err, contracts.ErrConflict) {
			t.Errorf("%s: err = %v, want ErrConflict", name, err)
		}
	}
	got, _ := s.ListMessages(ctx, u.ID, "thA")
	if len(got) != 1 || got[0].Content != "mine" {
		t.Fatalf("message was overwritten: %+v", got)
	}
	if other, _ := s.ListMessages(ctx, u.ID, "thB"); len(other) != 0 {
		t.Fatalf("message moved into another thread: %+v", other)
	}
	// An in-place rewrite by the same task stays allowed.
	orig.Content = "updated"
	if err := s.SaveMessage(ctx, u.ID, orig); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListMessages(ctx, u.ID, "thA"); len(got) != 1 || got[0].Content != "updated" {
		t.Fatalf("rewrite lost: %+v", got)
	}
}

func TestCreateSecret_OnlyCancelsDeletesOfItsOwnSealedNodes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := twoUsers(t, s)
	mk := func(u contracts.User, name string) contracts.Node {
		n, err := s.CreateNode(ctx, contracts.Node{UserID: u.ID, Name: name, Status: contracts.NodeStatusOnline, PubKey: "pk"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	na1, na2, nb := mk(a, "a1"), mk(a, "a2"), mk(b, "b1")
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, ID: "openai-main", Kind: "env", Label: "k"},
		map[string]string{na1.ID: "C1", na2.ID: "C2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteSecret(ctx, a.ID, "openai-main"); err != nil {
		t.Fatal(err)
	}
	// Another tenant re-uses the id: A's queued deletes must survive.
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: b.ID, ID: "openai-main", Kind: "env", Label: "k"},
		map[string]string{nb.ID: "CB"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []contracts.Node{na1, na2} {
		if pd, _ := s.PendingDeletes(ctx, n.ID); len(pd) != 1 {
			t.Fatalf("another tenant cancelled the delete on %s: %v", n.Name, pd)
		}
	}
	if _, err := s.DeleteSecret(ctx, b.ID, "openai-main"); err != nil {
		t.Fatal(err)
	}
	// The same owner re-creating the id sealed only to a1 cancels a1's delete only.
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, ID: "openai-main", Kind: "env", Label: "k"},
		map[string]string{na1.ID: "C1b"}); err != nil {
		t.Fatal(err)
	}
	if pd, _ := s.PendingDeletes(ctx, na1.ID); len(pd) != 0 {
		t.Errorf("a1 still has a delete for a secret it is about to receive: %v", pd)
	}
	if pd, _ := s.PendingDeletes(ctx, na2.ID); len(pd) != 1 {
		t.Errorf("a2 lost its pending delete: %v", pd)
	}
}

func TestRedeemJoinToken_KeyRuleKeepsOrQueuesSecrets(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, _ := twoUsers(t, s)
	n, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n", Status: contracts.NodeStatusOnline})
	redeem := func(tok, key string) error {
		if err := s.CreateJoinToken(ctx, a.ID, n.ID, tok, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		_, err := s.RedeemJoinToken(ctx, tok, time.Now(), contracts.NodeRegistration{NodeTokenHash: "h-" + tok, PubKey: key})
		return err
	}
	if err := redeem("j1", "KEY1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, ID: "s1", Kind: "env", Label: "k"}, map[string]string{n.ID: "C"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AckSecret(ctx, a.ID, n.ID, "s1", true, ""); err != nil {
		t.Fatal(err)
	}
	// register --force with the same key keeps the delivered secret tracked...
	if err := redeem("j2", "KEY1"); err != nil {
		t.Fatal(err)
	}
	// ...a different key is rejected and changes nothing.
	if err := redeem("j3", "KEY2"); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Fatalf("different key: err = %v", err)
	}
	nodes, err := s.DeleteSecret(ctx, a.ID, "s1")
	if err != nil || len(nodes) != 1 || nodes[0] != n.ID {
		t.Fatalf("DeleteSecret after re-register = %v, %v (node lost its secret_nodes row)", nodes, err)
	}
	if pd, _ := s.PendingDeletes(ctx, n.ID); len(pd) != 1 {
		t.Fatalf("no delete queued for the node: %v", pd)
	}

	// A node that had no key yet but holds a delivered row gets a delete queued.
	n2, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n2", Status: contracts.NodeStatusOnline})
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, ID: "s2", Kind: "env", Label: "k"}, map[string]string{n2.ID: "C"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AckSecret(ctx, a.ID, n2.ID, "s2", true, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateJoinToken(ctx, a.ID, n2.ID, "j4", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemJoinToken(ctx, "j4", time.Now(), contracts.NodeRegistration{NodeTokenHash: "h4", PubKey: "KEY9"}); err != nil {
		t.Fatal(err)
	}
	if pd, _ := s.PendingDeletes(ctx, n2.ID); len(pd) != 1 || pd[0] != "s2" {
		t.Fatalf("PendingDeletes(n2) = %v, want [s2]", pd)
	}
}

func TestDeleteSecret_CheckpointsWAL(t *testing.T) {
	dir := t.TempDir()
	cs, err := New(dir, []byte("test-master-key"))
	if err != nil {
		t.Fatal(err)
	}
	s := cs.(*Store)
	defer s.Close()
	ctx := context.Background()
	u := mkUser(t, s, "w@x.io")
	n, _ := s.CreateNode(ctx, contracts.Node{UserID: u.ID, Name: "n", Status: contracts.NodeStatusOnline, PubKey: "pk"})
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: u.ID, ID: "s1", Kind: "env", Label: "k"}, map[string]string{n.ID: "SEALED-CIPHERTEXT"}); err != nil {
		t.Fatal(err)
	}
	wal := filepath.Join(dir, "control.db-wal")
	if fi, err := os.Stat(wal); err != nil || fi.Size() == 0 {
		t.Skipf("no WAL content to fold (stat=%v)", err)
	}
	if _, err := s.DeleteSecret(ctx, u.ID, "s1"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(wal); err == nil && fi.Size() != 0 {
		t.Fatalf("WAL still holds %d bytes after DeleteSecret", fi.Size())
	}

	n2, _ := s.CreateNode(ctx, contracts.Node{UserID: u.ID, Name: "n2", Status: contracts.NodeStatusOnline, PubKey: "pk"})
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: u.ID, ID: "s2", Kind: "env", Label: "k"}, map[string]string{n2.ID: "SEALED-CIPHERTEXT"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, u.ID, n2.ID); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(wal); err == nil && fi.Size() != 0 {
		t.Fatalf("WAL still holds %d bytes after DeleteNode", fi.Size())
	}
}
