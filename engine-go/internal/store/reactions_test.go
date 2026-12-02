package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestSQLite_Reactions(t *testing.T) {
	st := newVaultStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "react@example.com", "R", "hash")
	if err != nil {
		t.Fatal(err)
	}
	th, err := st.CreateThread(ctx, u.ID, contracts.Thread{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMessage(ctx, u.ID, contracts.Message{ID: "m1", ThreadID: th.ID, Role: "assistant", Content: "x", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetReaction(ctx, u.ID, "m1", "nope", true); !errors.Is(err, contracts.ErrReactionInvalid) {
		t.Fatalf("text emoji: %v", err)
	}
	if _, err := st.SetReaction(ctx, u.ID, "ghost", "👍", true); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
	for i := 0; i < 2; i++ { // idempotent
		if tid, err := st.SetReaction(ctx, u.ID, "m1", "👍", true); err != nil || tid != th.ID {
			t.Fatalf("set: %q %v", tid, err)
		}
	}
	got, _ := st.ListReactions(ctx, u.ID, th.ID)
	if len(got["m1"]) != 1 || got["m1"][0].Count != 1 || !got["m1"][0].Mine {
		t.Fatalf("list = %+v", got)
	}
	if _, err := st.SetReaction(ctx, u.ID, "m1", "👍", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.MessageReactions(ctx, u.ID, "m1"); len(got) != 0 {
		t.Fatalf("after remove = %+v", got)
	}
	// the cap on distinct emojis
	pool := []string{"👍", "❤️", "😂", "🎉", "🤔", "👀", "🔥", "🙏", "💯", "😮", "😢", "👏", "🚀"}
	var last error
	for _, e := range pool {
		_, last = st.SetReaction(ctx, u.ID, "m1", e, true)
	}
	if !errors.Is(last, contracts.ErrReactionInvalid) {
		t.Fatalf("13th emoji should be refused, got %v", last)
	}
}

func TestSQLite_ReactionsDroppedWithThread(t *testing.T) {
	st := newVaultStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "react-del@example.com", "R", "hash")
	if err != nil {
		t.Fatal(err)
	}
	th, _ := st.CreateThread(ctx, u.ID, contracts.Thread{Title: "t"})
	if err := st.SaveMessage(ctx, u.ID, contracts.Message{ID: "m1", ThreadID: th.ID, Role: "assistant", Content: "x", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetReaction(ctx, u.ID, "m1", "👍", true); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteThread(ctx, u.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.control.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_reactions WHERE user_id=?`, u.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("orphan reactions = %d, err %v", n, err)
	}
}

func TestSQLite_ReactionsConcurrentCapAndVariationSelectors(t *testing.T) {
	st := newVaultStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "reactrace@example.com", "R", "hash")
	if err != nil {
		t.Fatal(err)
	}
	th, _ := st.CreateThread(ctx, u.ID, contracts.Thread{Title: "t"})
	if err := st.SaveMessage(ctx, u.ID, contracts.Message{ID: "m1", ThreadID: th.ID, Role: "assistant", Content: "x", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	pool := []rune("👍😂🎉🤔👀🔥🙏💯😮😢👏🚀😊😎🥳🧡")
	var wg sync.WaitGroup
	errs := make(chan error, len(pool))
	for _, r := range pool {
		wg.Add(1)
		go func(e string) {
			defer wg.Done()
			_, err := st.SetReaction(ctx, u.ID, "m1", e, true)
			errs <- err
		}(string(r))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, contracts.ErrReactionInvalid) {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	got, _ := st.MessageReactions(ctx, u.ID, "m1")
	if len(got) != contracts.MaxReactionsPerMessage {
		t.Fatalf("reactions = %d, want exactly %d", len(got), contracts.MaxReactionsPerMessage)
	}

	// variation selectors fold into one reaction
	if err := st.SaveMessage(ctx, u.ID, contracts.Message{ID: "m2", ThreadID: th.ID, Role: "assistant", Content: "y", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{"❤", "❤️", "1️⃣", "1⃣"} {
		if _, err := st.SetReaction(ctx, u.ID, "m2", e, true); err != nil {
			t.Fatalf("set %q: %v", e, err)
		}
	}
	m2, _ := st.MessageReactions(ctx, u.ID, "m2")
	if len(m2) != 2 {
		t.Fatalf("m2 = %+v, want 2 distinct", m2)
	}
	if _, err := st.SetReaction(ctx, u.ID, "m2", "❤️", false); err != nil {
		t.Fatal(err)
	}
	if m2, _ = st.MessageReactions(ctx, u.ID, "m2"); len(m2) != 1 {
		t.Fatalf("after remove = %+v", m2)
	}
}
