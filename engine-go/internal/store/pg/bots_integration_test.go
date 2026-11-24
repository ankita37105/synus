package pg

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"io/fs"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/storetest"
)

// Phase 1 bots suite and the migration 027 backfill. Skipped unless
// SYNUS_TEST_DATABASE_URL is set (see newTestStore).
func TestPG_BotsSuite(t *testing.T) { storetest.RunBots(t, newTestStore(t)) }

// backfillStatements returns the statements between "-- backfill:begin" and
// "-- backfill:end" of migration 027, so the test runs the exact migration SQL.
func backfillStatements(t *testing.T) []string {
	t.Helper()
	b, err := fs.ReadFile(migrationsFS, "migrations/027_bots.sql")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i, j := strings.Index(s, "-- backfill:begin"), strings.Index(s, "-- backfill:end")
	if i < 0 || j < i {
		t.Fatal("027_bots.sql: backfill markers missing")
	}
	var lines []string
	for _, l := range strings.Split(s[i:j], "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "--") {
			lines = append(lines, l)
		}
	}
	var out []string
	for _, st := range strings.Split(strings.Join(lines, "\n"), ";\n") {
		if st = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(st), ";")); st != "" {
			out = append(out, st)
		}
	}
	if len(out) != 5 {
		t.Fatalf("backfill has %d statements, want 5", len(out))
	}
	return out
}

func TestPG_BotsBackfill(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	stmts := backfillStatements(t)

	legacy := mkUser(t, s, "legacy@example.com")
	plain := mkUser(t, s, "plain@example.com")
	lazy := mkUser(t, s, "lazy@example.com")
	if err := s.SaveAgentProfile(ctx, legacy.ID, contracts.AgentProfile{Name: "Iris Bot", Shape: "square", Color: "#EC4899"}); err != nil {
		t.Fatal(err)
	}
	lazyBot, err := s.DefaultBot(ctx, lazy.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Pre-027 shaped rows: no bot, no kind, no author.
	th, _ := s.CreateThread(ctx, legacy.ID, contracts.Thread{Title: "old chat"})
	pth, _ := s.CreateThread(ctx, plain.ID, contracts.Thread{Title: "plain chat"})
	other := "already-linked"
	linked, _ := s.CreateThread(ctx, legacy.ID, contracts.Thread{Title: "linked", BotID: other, Kind: contracts.ThreadKindDM})
	for _, m := range []contracts.Message{
		{ID: "u", ThreadID: th.ID, Role: "user", Content: "a"},
		{ID: "a", ThreadID: th.ID, Role: "assistant", Content: "b"},
		{ID: "s", ThreadID: th.ID, Role: "system", Content: "c"},
		{ID: "x", ThreadID: th.ID, Role: "assistant", Content: "d", AuthorKind: contracts.AuthorSystem},
	} {
		if err := s.SaveMessage(ctx, legacy.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	tk, err := s.CreateTask(ctx, contracts.Task{UserID: legacy.ID, ThreadID: th.ID, NodeID: "n", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}

	for run := 0; run < 2; run++ {
		for _, q := range stmts {
			if _, err := s.pool.Exec(ctx, q); err != nil {
				t.Fatalf("run %d: %v\n%s", run, err, q)
			}
		}
	}

	sum := md5.Sum([]byte(legacy.ID + ":synus-default-bot"))
	lb, err := s.DefaultBot(ctx, legacy.ID)
	if err != nil || lb.ID != hex.EncodeToString(sum[:]) || lb.Name != "Iris Bot" || lb.Handle != "iris-bot" ||
		lb.Avatar.Shape != "square" || lb.Avatar.Color != 8 || lb.Avatar.LegacyColor != "#EC4899" ||
		lb.MemoryPolicy != contracts.MemorySharedPrivate || !lb.IsDefault {
		t.Fatalf("legacy default = %+v %v", lb, err)
	}
	pb, err := s.DefaultBot(ctx, plain.ID)
	if err != nil || pb.Name != "Synus" || pb.Handle != "synus" || pb.Avatar.Shape != "orb" || pb.Avatar.Color != 1 {
		t.Fatalf("plain default = %+v %v", pb, err)
	}
	for _, u := range []string{legacy.ID, plain.ID, lazy.ID} {
		if l, _ := s.ListBots(ctx, u, true); len(l) != 1 {
			t.Fatalf("user %s has %d bots after two backfills", u, len(l))
		}
	}
	if lz, _ := s.DefaultBot(ctx, lazy.ID); lz.ID != lazyBot.ID {
		t.Fatalf("backfill replaced an existing default bot")
	}

	if g, _ := s.GetThread(ctx, legacy.ID, th.ID); g.BotID != lb.ID || g.Kind != contracts.ThreadKindTopic {
		t.Fatalf("old thread = %+v", g)
	}
	if g, _ := s.GetThread(ctx, plain.ID, pth.ID); g.BotID != pb.ID || g.Kind != contracts.ThreadKindTopic {
		t.Fatalf("plain thread = %+v", g)
	}
	if g, _ := s.GetThread(ctx, legacy.ID, linked.ID); g.BotID != other || g.Kind != contracts.ThreadKindDM {
		t.Fatalf("linked thread changed = %+v", g)
	}
	if g, _ := s.GetTask(ctx, legacy.ID, tk.ID); g.BotID != lb.ID {
		t.Fatalf("task bot = %q", g.BotID)
	}
	msgs, _ := s.ListMessages(ctx, legacy.ID, th.ID)
	want := map[string]string{"u": "user", "a": "bot", "s": "system", "x": "system"}
	for _, m := range msgs {
		if m.AuthorKind != want[m.ID] {
			t.Fatalf("message %s author = %q, want %q", m.ID, m.AuthorKind, want[m.ID])
		}
	}
}
