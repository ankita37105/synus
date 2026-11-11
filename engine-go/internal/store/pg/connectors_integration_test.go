package pg

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/store/storetest"
)

// TestPG_ConnectorsSuite runs the connector persistence suite on Postgres
// (skipped unless SYNUS_TEST_DATABASE_URL is set; uses a throwaway schema).
func TestPG_ConnectorsSuite(t *testing.T) {
	storetest.RunConnectors(t, newTestStore(t))
}

func TestPG_UpdateConnectorIsConditional(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "upd@example.com", "N", "hash")
	if err != nil {
		t.Fatal(err)
	}
	rec := connectors.Record{Connector: connectors.Connector{ID: "c1", UserID: u.ID, Type: "github", Label: "g", Status: "connected"}, Blob: []byte("v1")}
	if err := st.UpdateConnector(ctx, rec, []byte("v0")); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatalf("update of a missing row: %v", err)
	}
	if _, err := st.GetConnector(ctx, u.ID, "c1"); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatal("UpdateConnector inserted a row")
	}
	if err := st.PutConnector(ctx, rec); err != nil {
		t.Fatal(err)
	}
	next := rec
	next.Blob, next.Status = []byte("v2"), "expired"
	if err := st.UpdateConnector(ctx, next, []byte("stale")); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatalf("stale version accepted: %v", err)
	}
	if err := st.UpdateConnector(ctx, next, []byte("v1")); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetConnector(ctx, u.ID, "c1"); string(got.Blob) != "v2" || got.Status != "expired" {
		t.Fatalf("got %+v", got)
	}
	_ = st.DeleteConnector(ctx, u.ID, "c1")
	if err := st.UpdateConnector(ctx, next, []byte("v2")); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatalf("deleted row updated: %v", err)
	}
}

func TestPG_PendingCappedAndPurged(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _ := st.CreateUser(ctx, "pend@example.com", "N", "hash")
	base := time.Now().UTC().Truncate(time.Second)
	count := func() int {
		var n int
		if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM connector_pending WHERE user_id = $1`, u.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for i := 0; i < connectors.MaxPendingPerUser+5; i++ {
		if err := st.PutPending(ctx, connectors.Pending{Key: fmt.Sprintf("k%02d", i), UserID: u.ID, Blob: []byte("p"),
			ExpiresAt: base.Add(connectors.PendingTTL + time.Duration(i)*time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(); n != connectors.MaxPendingPerUser {
		t.Fatalf("pending rows = %d", n)
	}
	if _, err := st.TakePending(ctx, "k00", base); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatal("oldest flow kept beyond the cap")
	}
	_ = st.PutPending(ctx, connectors.Pending{Key: "late", UserID: u.ID, Blob: []byte("p"), ExpiresAt: base.Add(3 * connectors.PendingTTL)})
	if n := count(); n != 1 {
		t.Fatalf("expired rows not purged: %d", n)
	}
}

// TestPG_LockConnectorSerializes: the advisory lock lives on its own
// connection, so concurrent holders (as on two replicas) never overlap,
// holders can still query the pool, other connectors are independent, a
// waiter gives up with its context, and unlock is idempotent.
func TestPG_LockConnectorSerializes(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _ := st.CreateUser(ctx, "lock@example.com", "N", "hash")

	var inside, overlaps atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := st.LockConnector(ctx, u.ID, "c1")
			if err != nil {
				t.Error(err)
				return
			}
			if inside.Add(1) > 1 {
				overlaps.Add(1)
			}
			if _, err := st.GetConnector(ctx, u.ID, "c1"); !errors.Is(err, connectors.ErrNotFound) {
				t.Error(err)
			}
			time.Sleep(20 * time.Millisecond)
			inside.Add(-1)
			unlock()
			unlock()
		}()
	}
	wg.Wait()
	if overlaps.Load() != 0 {
		t.Fatalf("%d overlapping lock holders", overlaps.Load())
	}

	unlock, err := st.LockConnector(ctx, u.ID, "c1")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.LockConnector(ctx, u.ID, "c2")
	if err != nil {
		t.Fatal(err)
	}
	other()
	cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, err := st.LockConnector(cctx, u.ID, "c1"); err == nil {
		t.Fatal("acquired a held lock")
	}
	unlock()
	again, err := st.LockConnector(ctx, u.ID, "c1")
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	again()
}
