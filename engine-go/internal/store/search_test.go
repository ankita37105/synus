package store

import (
	"context"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestSearchMessages_StoreIsolationAndEscaping(t *testing.T) {
	st, err := New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := st.(*Store)
	ctx := context.Background()
	mk := func(email string) string {
		u, err := s.CreateUser(ctx, email, "N", "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	a, b := mk("a@example.com"), mk("b@example.com")
	ta, _ := s.CreateThread(ctx, a, contracts.Thread{Title: "A chat"})
	tb, _ := s.CreateThread(ctx, b, contracts.Thread{Title: "B chat"})
	_ = s.SaveMessage(ctx, a, contracts.Message{ID: "a1", ThreadID: ta.ID, Role: "user", Content: "alpha 100% beta_x", CreatedAt: time.Now()})
	_ = s.SaveMessage(ctx, b, contracts.Message{ID: "b1", ThreadID: tb.ID, Role: "user", Content: "alpha only b", CreatedAt: time.Now()})
	_ = s.SaveMessage(ctx, a, contracts.Message{ID: "orphan", ThreadID: "gone", Role: "user", Content: "alpha orphan", CreatedAt: time.Now()})

	got, err := s.SearchMessages(ctx, a, "ALPHA", 10)
	if err != nil || len(got) != 1 || got[0].MessageID != "a1" || got[0].ThreadTitle != "A chat" {
		t.Fatalf("a hits = %+v err=%v", got, err)
	}
	// one-character terms are dropped (contracts.MinSearchTermRunes), so wildcards are tested inside longer terms
	for _, q := range []string{"0%", "_x", `\`, "100%"} {
		r, err := s.SearchMessages(ctx, a, q, 10)
		if q == `\` {
			if err != nil || len(r) != 0 {
				t.Fatalf("%q: %v %v", q, r, err)
			}
			continue
		}
		if err != nil || len(r) != 1 {
			t.Fatalf("%q: %v %v", q, r, err)
		}
	}
	if r, _ := s.SearchMessages(ctx, a, "%%", 10); len(r) != 0 {
		t.Fatalf("%%%% must match literally, got %v", r)
	}
	if r, _ := s.SearchMessages(ctx, b, "beta", 10); len(r) != 0 {
		t.Fatalf("b saw a's message: %v", r)
	}
	if r, _ := s.SearchMessages(ctx, b, "alpha", 10); len(r) != 1 || r[0].MessageID != "b1" {
		t.Fatalf("b hits = %v", r)
	}
}
