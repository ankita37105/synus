package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// BotRulesStore is what the bot rules suite needs: users, bots and the rules.
type BotRulesStore interface {
	contracts.Store
	contracts.BotStore
	contracts.BotRuleStore
}

// RunBotRules runs the Phase 4 per-bot rules suite (rules, reviewer mode,
// connector access, review log) against st.
func RunBotRules(t *testing.T, st BotRulesStore) {
	ctx := context.Background()
	var seq atomic.Int64
	user := func(t *testing.T) string {
		t.Helper()
		u, err := st.CreateUser(ctx, fmt.Sprintf("rules-%d-%d@example.com", time.Now().UnixNano(), seq.Add(1)), "N", "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	bot := func(t *testing.T, u, name string) string {
		t.Helper()
		b, err := st.CreateBot(ctx, contracts.Bot{UserID: u, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return b.ID
	}

	t.Run("defaults_save_normalise", func(t *testing.T) {
		u := user(t)
		b := bot(t, u, "Ops")
		r, err := st.GetBotRules(ctx, u, b)
		if err != nil || r.UserID != u || r.BotID != b || r.Rules != "" || len(r.Allow) != 0 || len(r.Block) != 0 ||
			r.Reviewer != contracts.ReviewerOff || r.Allow == nil || r.Block == nil {
			t.Fatalf("default rules = %+v %v", r, err)
		}
		saved, err := st.SaveBotRules(ctx, contracts.BotRules{UserID: u, BotID: b, Rules: "never email outsiders",
			Allow: []string{" gmail_send ", "GMAIL_SEND", "", "read email"}, Block: []string{"rm -rf *", "rm -rf *"}})
		if err != nil {
			t.Fatal(err)
		}
		if saved.Reviewer != contracts.ReviewerOff || strings.Join(saved.Allow, "|") != "gmail_send|read email" ||
			strings.Join(saved.Block, "|") != "rm -rf *" || saved.UpdatedAt.IsZero() {
			t.Fatalf("saved = %+v", saved)
		}
		got, err := st.GetBotRules(ctx, u, b)
		if err != nil || got.Rules != "never email outsiders" || strings.Join(got.Allow, "|") != "gmail_send|read email" ||
			got.Reviewer != contracts.ReviewerOff || got.UpdatedAt.IsZero() {
			t.Fatalf("get = %+v %v", got, err)
		}
		// Replace, not merge.
		if _, err := st.SaveBotRules(ctx, contracts.BotRules{UserID: u, BotID: b, Reviewer: contracts.ReviewerStrict}); err != nil {
			t.Fatal(err)
		}
		got, _ = st.GetBotRules(ctx, u, b)
		if got.Rules != "" || len(got.Allow) != 0 || len(got.Block) != 0 || got.Reviewer != contracts.ReviewerStrict {
			t.Fatalf("replaced = %+v", got)
		}
		// A second bot is independent.
		b2 := bot(t, u, "Writer")
		if g2, _ := st.GetBotRules(ctx, u, b2); g2.Reviewer != contracts.ReviewerOff {
			t.Fatalf("other bot rules = %+v", g2)
		}
	})

	t.Run("limits", func(t *testing.T) {
		u := user(t)
		b := bot(t, u, "Ops")
		bad := map[string]contracts.BotRules{
			"reviewer": {UserID: u, BotID: b, Reviewer: "paranoid"},
			"rules":    {UserID: u, BotID: b, Rules: strings.Repeat("é", contracts.MaxBotRulesRunes+1)},
			"entry":    {UserID: u, BotID: b, Allow: []string{strings.Repeat("x", contracts.MaxBotListRunes+1)}},
		}
		var many []string
		for i := 0; i <= contracts.MaxBotListEntries; i++ {
			many = append(many, fmt.Sprintf("tool_%d", i))
		}
		bad["too many allow"] = contracts.BotRules{UserID: u, BotID: b, Allow: many}
		bad["too many block"] = contracts.BotRules{UserID: u, BotID: b, Block: many}
		for name, r := range bad {
			if _, err := st.SaveBotRules(ctx, r); !errors.Is(err, contracts.ErrBotRulesInvalid) {
				t.Errorf("%s: err = %v, want ErrBotRulesInvalid", name, err)
			}
		}
		// Exactly at the limits is fine (duplicates collapse before counting).
		ok := contracts.BotRules{UserID: u, BotID: b, Rules: strings.Repeat("é", contracts.MaxBotRulesRunes),
			Allow: append(many[:contracts.MaxBotListEntries:contracts.MaxBotListEntries], "TOOL_0"),
			Block: []string{strings.Repeat("y", contracts.MaxBotListRunes)}, Reviewer: contracts.ReviewerReview}
		if _, err := st.SaveBotRules(ctx, ok); err != nil {
			t.Fatalf("at the limits: %v", err)
		}
		// A failed save changes nothing.
		got, _ := st.GetBotRules(ctx, u, b)
		if got.Reviewer != contracts.ReviewerReview {
			t.Fatalf("after failed saves = %+v", got)
		}
	})

	t.Run("owner_scoping", func(t *testing.T) {
		a, other := user(t), user(t)
		ba := bot(t, a, "A bot")
		if _, err := st.GetBotRules(ctx, other, ba); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("get other's bot = %v", err)
		}
		if _, err := st.SaveBotRules(ctx, contracts.BotRules{UserID: other, BotID: ba}); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("save other's bot = %v", err)
		}
		if _, err := st.GetBotRules(ctx, a, "no-such-bot"); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("unknown bot = %v", err)
		}
		if err := st.SetBotConnector(ctx, contracts.BotConnector{UserID: other, BotID: ba, ConnectorID: "c1", Access: contracts.ConnOff}); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("connector other's bot = %v", err)
		}
		if _, err := st.ListBotConnectors(ctx, other, ba); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("list connectors other's bot = %v", err)
		}
		if _, err := st.AddReview(ctx, contracts.ReviewEntry{UserID: other, BotID: ba, Verdict: contracts.VerdictDeny}); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("review other's bot = %v", err)
		}
		if _, err := st.ListReviews(ctx, other, ba, time.Time{}, 10); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("list reviews other's bot = %v", err)
		}
	})

	t.Run("connectors", func(t *testing.T) {
		u := user(t)
		b := bot(t, u, "Ops")
		b2 := bot(t, u, "Other")
		if l, err := st.ListBotConnectors(ctx, u, b); err != nil || len(l) != 0 || l == nil {
			t.Fatalf("fresh = %+v %v", l, err)
		}
		set := func(bid, cid, acc string) {
			t.Helper()
			if err := st.SetBotConnector(ctx, contracts.BotConnector{UserID: u, BotID: bid, ConnectorID: cid, Access: acc}); err != nil {
				t.Fatalf("set %s %s: %v", cid, acc, err)
			}
		}
		set(b, "gmail", contracts.ConnRead)
		set(b, "github", contracts.ConnOff)
		set(b2, "gmail", contracts.ConnOff)
		l, _ := st.ListBotConnectors(ctx, u, b)
		if len(l) != 2 || l[0].ConnectorID != "github" || l[0].Access != contracts.ConnOff ||
			l[1].ConnectorID != "gmail" || l[1].Access != contracts.ConnRead || l[1].UpdatedAt.IsZero() ||
			l[1].UserID != u || l[1].BotID != b {
			t.Fatalf("list = %+v", l)
		}
		// Upsert.
		set(b, "gmail", contracts.ConnOff)
		l, _ = st.ListBotConnectors(ctx, u, b)
		if len(l) != 2 || l[1].Access != contracts.ConnOff {
			t.Fatalf("after upsert = %+v", l)
		}
		// Write deletes the row (default).
		set(b, "gmail", contracts.ConnWrite)
		l, _ = st.ListBotConnectors(ctx, u, b)
		if len(l) != 1 || l[0].ConnectorID != "github" {
			t.Fatalf("after write = %+v", l)
		}
		set(b, "never-set", contracts.ConnWrite) // deleting a missing row is fine
		// Other bot unaffected.
		if l2, _ := st.ListBotConnectors(ctx, u, b2); len(l2) != 1 || l2[0].Access != contracts.ConnOff {
			t.Fatalf("other bot = %+v", l2)
		}
		if err := st.SetBotConnector(ctx, contracts.BotConnector{UserID: u, BotID: b, ConnectorID: "x", Access: "admin"}); !errors.Is(err, contracts.ErrBotRulesInvalid) {
			t.Fatalf("bad access = %v", err)
		}
	})

	t.Run("reviews", func(t *testing.T) {
		u := user(t)
		b := bot(t, u, "Ops")
		b2 := bot(t, u, "Other")
		base := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
		var ids []string
		for i := 0; i < 5; i++ {
			id, err := st.AddReview(ctx, contracts.ReviewEntry{UserID: u, BotID: b, TaskID: "t1", ThreadID: "th", NodeID: "n",
				Tool: fmt.Sprintf("tool%d", i), Summary: strings.Repeat("s", 400), ArgsDigest: "abc", Verdict: contracts.VerdictDeny,
				Source: contracts.ReviewByBlockList, Reason: strings.Repeat("r", 600), Model: "m", Bypass: i%2 == 0, Where: "hub",
				CreatedAt: base.Add(time.Duration(i) * time.Minute)})
			if err != nil || id == "" {
				t.Fatalf("AddReview %d: %q %v", i, id, err)
			}
			ids = append(ids, id)
		}
		if _, err := st.AddReview(ctx, contracts.ReviewEntry{UserID: u, BotID: b2, Tool: "elsewhere", Verdict: contracts.VerdictApprove, Source: contracts.ReviewByReviewer}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddReview(ctx, contracts.ReviewEntry{UserID: u, BotID: b, Verdict: "maybe"}); !errors.Is(err, contracts.ErrBotRulesInvalid) {
			t.Fatalf("bad verdict = %v", err)
		}
		all, err := st.ListReviews(ctx, u, b, time.Time{}, 0)
		if err != nil || len(all) != 5 {
			t.Fatalf("list = %d %v", len(all), err)
		}
		for i, e := range all { // newest first
			if e.ID != ids[4-i] || e.Tool != fmt.Sprintf("tool%d", 4-i) {
				t.Fatalf("order[%d] = %s (%s)", i, e.Tool, e.ID)
			}
		}
		e := all[0]
		if len([]rune(e.Summary)) != 300 || len([]rune(e.Reason)) != 500 || e.TaskID != "t1" || e.ThreadID != "th" ||
			e.NodeID != "n" || e.ArgsDigest != "abc" || e.Verdict != contracts.VerdictDeny || e.Source != contracts.ReviewByBlockList ||
			e.Model != "m" || !e.Bypass || e.Where != "hub" || e.UserID != u || e.BotID != b ||
			!e.CreatedAt.Equal(base.Add(4*time.Minute)) {
			t.Fatalf("entry = %+v", e)
		}
		// Limit and cursor.
		page, _ := st.ListReviews(ctx, u, b, time.Time{}, 2)
		if len(page) != 2 || page[1].ID != ids[3] {
			t.Fatalf("page 1 = %+v", page)
		}
		page2, _ := st.ListReviews(ctx, u, b, page[1].CreatedAt, 10)
		if len(page2) != 3 || page2[0].ID != ids[2] {
			t.Fatalf("page 2 = %d first=%v", len(page2), page2)
		}
		// Per-bot.
		if l, _ := st.ListReviews(ctx, u, b2, time.Time{}, 10); len(l) != 1 || l[0].Tool != "elsewhere" {
			t.Fatalf("other bot = %+v", l)
		}
		// Prune.
		n, err := st.PruneReviews(ctx, base.Add(150*time.Second)) // drops i = 0, 1, 2 (0, 60, 120 s)
		if err != nil || n < 3 {
			t.Fatalf("prune = %d %v", n, err)
		}
		left, _ := st.ListReviews(ctx, u, b, time.Time{}, 10)
		if len(left) != 2 || left[1].ID != ids[3] {
			t.Fatalf("after prune = %+v", left)
		}
		if n2, _ := st.PruneReviews(ctx, base.Add(150*time.Second)); n2 != 0 {
			// Other test users' rows older than the cutoff may exist; only ours must be gone.
			if l, _ := st.ListReviews(ctx, u, b, time.Time{}, 10); len(l) != 2 {
				t.Fatalf("second prune changed ours: %+v", l)
			}
		}
	})
}
