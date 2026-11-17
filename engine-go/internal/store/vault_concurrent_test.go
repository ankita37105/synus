package store

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// TestVaultConcurrentReadWrite hammers one vault with parallel writers and
// readers (threads, messages, events, FTS search) to prove the writer/read-pool
// split neither deadlocks, returns "database is locked", nor loses writes.
func TestVaultConcurrentReadWrite(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	const uid = "u-conc"
	th, err := s.CreateThread(ctx, uid, contracts.Thread{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	const writers, perWriter, readers = 6, 25, 8
	var wg sync.WaitGroup
	errc := make(chan error, 1024)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				id := fmt.Sprintf("w%d-%d", w, i)
				if err := s.SaveMessage(ctx, uid, contracts.Message{ID: id, ThreadID: th.ID, Role: "user", Content: "hello " + id}); err != nil {
					errc <- err
				}
				if _, err := s.AppendEvent(ctx, uid, contracts.SyncEvent{ThreadID: th.ID, Kind: "k", Payload: []byte(`{}`)}); err != nil {
					errc <- err
				}
				if err := s.UpsertChunk(ctx, uid, "c"+id, th.ID, "alpha beta "+id, nil); err != nil {
					errc <- err
				}
			}
		}(w)
	}
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				if _, err := s.ListThreads(ctx, uid); err != nil {
					errc <- err
				}
				if _, err := s.ListMessages(ctx, uid, th.ID); err != nil {
					errc <- err
				}
				if _, err := s.HeadSeq(ctx, uid); err != nil {
					errc <- err
				}
				if _, err := s.GetThread(ctx, uid, th.ID); err != nil {
					errc <- err
				}
				if _, err := s.HybridSearch(ctx, uid, "alpha", nil, 5); err != nil {
					errc <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Fatalf("concurrent op failed: %v", err)
	}
	msgs, err := s.ListMessages(ctx, uid, th.ID)
	if err != nil || len(msgs) != writers*perWriter {
		t.Fatalf("messages = %d, err %v; want %d", len(msgs), err, writers*perWriter)
	}
	if head, _ := s.HeadSeq(ctx, uid); head != int64(writers*perWriter) {
		t.Fatalf("head seq = %d, want %d", head, writers*perWriter)
	}
	got, err := s.HybridSearch(ctx, uid, "alpha", nil, 5)
	if err != nil || len(got) == 0 {
		t.Fatalf("search: %d hits, err %v", len(got), err)
	}
}
