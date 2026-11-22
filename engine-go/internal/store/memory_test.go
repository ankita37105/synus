package store

import (
	"context"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_MemorySuite(t *testing.T) {
	needFTS5(t)
	storetest.RunMemory(t, newTestStore(t))
}

// The one-off sweep prunes orphans left by deletes from before purgeMemories
// pruned them, but not an entity an extraction just created.
func TestSQLite_MemoryEntitySweep(t *testing.T) {
	needFTS5(t)
	s := newTestStore(t)
	ctx := context.Background()
	u, err := s.CreateUser(ctx, "sweep@example.com", "N", "hash")
	if err != nil {
		t.Fatal(err)
	}
	stale, err := s.UpsertEntity(ctx, contracts.MemEntity{UserID: u.ID, Name: "par-1.txt", Type: "file"})
	if err != nil {
		t.Fatal(err)
	}
	fresh, _ := s.UpsertEntity(ctx, contracts.MemEntity{UserID: u.ID, Name: "fresh", Type: "other"})
	kept, _ := s.UpsertEntity(ctx, contracts.MemEntity{UserID: u.ID, Name: "kept", Type: "other"})
	m, _, err := s.AddMemory(ctx, contracts.Memory{UserID: u.ID, Kind: contracts.MemFact, Text: "kept is mentioned"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMention(ctx, u.ID, m, kept.ID); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UnixMilli() - 2*orphanSweepGrace
	if _, err := s.control.ExecContext(ctx, `UPDATE mem_entities SET updated_at = ? WHERE id IN (?, ?)`, old, stale.ID, kept.ID); err != nil {
		t.Fatal(err)
	}
	es, err := s.SearchEntities(ctx, u.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range es {
		got[e.ID] = true
	}
	if got[stale.ID] || !got[fresh.ID] || !got[kept.ID] {
		t.Fatalf("after sweep = %+v (want fresh and kept only)", es)
	}
}
