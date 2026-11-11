package pg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestPG_SaveMessageCannotHijackAnotherMessage(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "m@x.io")
	orig := contracts.Message{ID: "m1", ThreadID: "thA", Role: "assistant", Content: "mine", TaskID: "t1"}
	if _, err := s.CreateThread(ctx, u.ID, contracts.Thread{ID: "thA", Title: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateThread(ctx, u.ID, contracts.Thread{ID: "thB", Title: "b"}); err != nil {
		t.Fatal(err)
	}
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
	if got, _ := s.ListMessages(ctx, u.ID, "thA"); len(got) != 1 || got[0].Content != "mine" {
		t.Fatalf("message was overwritten: %+v", got)
	}
	if other, _ := s.ListMessages(ctx, u.ID, "thB"); len(other) != 0 {
		t.Fatalf("message moved: %+v", other)
	}
	orig.Content = "updated"
	if err := s.SaveMessage(ctx, u.ID, orig); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListMessages(ctx, u.ID, "thA"); len(got) != 1 || got[0].Content != "updated" {
		t.Fatalf("rewrite lost: %+v", got)
	}
}

func TestPG_CreateSecretOnlyCancelsDeletesOfItsSealedNodes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mkUser(t, s, "a@x.io")
	n1, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n1", Status: "online"})
	n2, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n2", Status: "online"})
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, ID: "S", Kind: "env", Label: "k"},
		map[string]string{n1.ID: "C1", n2.ID: "C2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteSecret(ctx, a.ID, "S"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, ID: "S", Kind: "env", Label: "k"},
		map[string]string{n1.ID: "C1b"}); err != nil {
		t.Fatal(err)
	}
	if pd, _ := s.PendingDeletes(ctx, n1.ID); len(pd) != 0 {
		t.Errorf("n1 delete not cancelled: %v", pd)
	}
	if pd, _ := s.PendingDeletes(ctx, n2.ID); len(pd) != 1 {
		t.Errorf("n2 lost its pending delete: %v", pd)
	}
}

func TestPG_RedeemJoinTokenKeyRule(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mkUser(t, s, "a@x.io")
	n, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n", Status: "online"})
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
	if err := redeem("j2", "KEY1"); err != nil { // same key (register --force)
		t.Fatal(err)
	}
	if err := redeem("j3", "KEY2"); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Fatalf("different key: err = %v", err)
	}
	nodes, err := s.DeleteSecret(ctx, a.ID, "s1")
	if err != nil || len(nodes) != 1 || nodes[0] != n.ID {
		t.Fatalf("DeleteSecret = %v, %v (node lost its secret_nodes row)", nodes, err)
	}
	if pd, _ := s.PendingDeletes(ctx, n.ID); len(pd) != 1 {
		t.Fatalf("no delete queued: %v", pd)
	}

	// Keyless node holding a delivered row: a delete is queued before the rows go.
	n2, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n2", Status: "online"})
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
		t.Fatalf("PendingDeletes(n2) = %v", pd)
	}
}
