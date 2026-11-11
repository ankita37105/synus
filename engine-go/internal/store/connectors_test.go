package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_ConnectorsSuite(t *testing.T) {
	storetest.RunConnectors(t, newTestStore(t))
}

// TestSQLite_UpdateConnectorIsConditional: a refresh that raced a delete or
// a reconnect must neither resurrect nor overwrite the row.
func TestSQLite_UpdateConnectorIsConditional(t *testing.T) {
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
	if _, err := st.GetConnector(ctx, u.ID, "c1"); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatal("deleted row resurrected")
	}
}

func TestSQLite_PendingCappedAndPurged(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _ := st.CreateUser(ctx, "pend@example.com", "N", "hash")
	v, _ := st.CreateUser(ctx, "pend2@example.com", "N", "hash")
	base := time.Now().UTC().Truncate(time.Second)
	exp := func(i int) time.Time { return base.Add(connectors.PendingTTL + time.Duration(i)*time.Second) }
	count := func(q string, args ...any) int {
		var n int
		if err := st.control.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	_ = st.PutPending(ctx, connectors.Pending{Key: "other", UserID: v.ID, Blob: []byte("p"), ExpiresAt: exp(0)})
	for i := 0; i < connectors.MaxPendingPerUser+5; i++ {
		if err := st.PutPending(ctx, connectors.Pending{Key: fmt.Sprintf("k%02d", i), UserID: u.ID, Blob: []byte("p"), ExpiresAt: exp(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(`SELECT count(*) FROM connector_pending WHERE user_id = ?`, u.ID); n != connectors.MaxPendingPerUser {
		t.Fatalf("pending rows = %d", n)
	}
	if _, err := st.TakePending(ctx, "k00", base); !errors.Is(err, connectors.ErrNotFound) {
		t.Fatal("oldest flow kept beyond the cap")
	}
	if _, err := st.TakePending(ctx, fmt.Sprintf("k%02d", connectors.MaxPendingPerUser+4), base); err != nil {
		t.Fatalf("newest flow dropped: %v", err)
	}
	// Another user's flow is untouched by the cap, but expired rows go on insert.
	if n := count(`SELECT count(*) FROM connector_pending WHERE user_id = ?`, v.ID); n != 1 {
		t.Fatalf("other user's pending = %d", n)
	}
	later := base.Add(2 * connectors.PendingTTL)
	_ = st.PutPending(ctx, connectors.Pending{Key: "late", UserID: v.ID, Blob: []byte("p"), ExpiresAt: later.Add(connectors.PendingTTL)})
	if n := count(`SELECT count(*) FROM connector_pending`); n != 1 {
		t.Fatalf("expired rows not purged: %d left", n)
	}
}
