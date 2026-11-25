package orch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

type fakeMemSearch struct {
	hits  []MemoryHit
	err   error
	gotK  int
	gotQ  string
	gotID string
	gotScope MemoryScope
}

func (f *fakeMemSearch) Search(_ context.Context, userID, query string, k int, scope MemoryScope) ([]MemoryHit, error) {
	f.gotID, f.gotQ, f.gotK, f.gotScope = userID, query, k, scope
	return f.hits, f.err
}

func TestBuildContext_SharedMemoryWithProvenance(t *testing.T) {
	e := newEnv(t)
	when := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)
	fs := &fakeMemSearch{hits: []MemoryHit{
		{Kind: "decision", Text: "Checkout uses postgres behind pgbouncer.", Node: "alpha", CreatedAt: when},
		{Text: "User prefers short replies."},
		{Kind: "fact", Text: "   "},
	}}
	e.o.SetMemorySearcher(fs)
	rc := e.o.BuildContext(e.ctx, e.user, "how is checkout hosted?", "", nil)
	if fs.gotK != sharedMemoryK || fs.gotID != e.user || fs.gotQ == "" {
		t.Fatalf("search called with user=%q q=%q k=%d", fs.gotID, fs.gotQ, fs.gotK)
	}
	if len(rc.Memory) != 2 {
		t.Fatalf("memory = %+v", rc.Memory)
	}
	if rc.Memory[0].Source != "decision, server alpha, 2026-11-20" || rc.Memory[0].Text != "Checkout uses postgres behind pgbouncer." {
		t.Fatalf("first = %+v", rc.Memory[0])
	}
	if rc.Memory[1].Source != "memory" {
		t.Fatalf("second = %+v", rc.Memory[1])
	}
}

func TestBuildContext_SharedMemoryFallsBackToFTS(t *testing.T) {
	e := newEnv(t)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{})
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "1", ThreadID: th.ID, Role: "user", Content: "pgbouncer sits in front of postgres"})
	for _, fs := range []*fakeMemSearch{{err: errors.New("down")}, {}} {
		e.o.SetMemorySearcher(fs)
		rc := e.o.BuildContext(e.ctx, e.user, "pgbouncer postgres", "", nil)
		if len(rc.Memory) != 1 || rc.Memory[0].Source != "message" {
			t.Fatalf("fallback (err=%v) = %+v", fs.err, rc.Memory)
		}
	}
}

func TestBuildContext_SharedMemoryMergedWithRecall(t *testing.T) {
	e := newEnv(t)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{})
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "1", ThreadID: th.ID, Role: "user", Content: "pgbouncer sits in front of postgres"})
	e.o.SetMemorySearcher(&fakeMemSearch{hits: []MemoryHit{
		{Kind: "decision", Text: "Checkout uses postgres behind pgbouncer."},
		{Kind: "fact", Text: "user:  pgbouncer sits in FRONT of postgres"}, // same text as the message chunk
	}})
	rc := e.o.BuildContext(e.ctx, e.user, "pgbouncer postgres", "", nil)
	if len(rc.Memory) != 2 || rc.Memory[0].Source != "decision" || rc.Memory[1].Source != "fact" {
		t.Fatalf("merged memory = %+v", rc.Memory)
	}

	// Shared memory first, recall after it, all inside the byte budget.
	big := make([]MemoryHit, 0, sharedMemoryK)
	for i := 0; i < 4; i++ {
		big = append(big, MemoryHit{Kind: "note", Text: strings.Repeat(string(rune('a'+i)), snippetMaxRunes)})
	}
	e.o.SetMemorySearcher(&fakeMemSearch{hits: big})
	rc = e.o.BuildContext(e.ctx, e.user, "pgbouncer postgres", "", nil)
	total := 0
	for _, m := range rc.Memory {
		total += len(m.Text)
	}
	if total > memoryBudgetBytes || len(rc.Memory) != 5 || rc.Memory[0].Source != "note" || rc.Memory[4].Source != "message" {
		t.Fatalf("budgeted merge: total=%d n=%d", total, len(rc.Memory))
	}
}
