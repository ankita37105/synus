package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/keyd"
)

func TestSQLite_KeydDEKsAndUseLog(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "kd@example.com", "N", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ActiveUserDEK(ctx, u.ID); !errors.Is(err, keyd.ErrNoDEK) {
		t.Fatalf("no key yet: %v", err)
	}
	ok, err := st.PutUserDEK(ctx, u.ID, 1, []byte("w1"))
	if err != nil || !ok {
		t.Fatalf("first key: %v %v", ok, err)
	}
	// A second creator racing for version 1 loses, and so does a skipped version.
	if ok, _ := st.PutUserDEK(ctx, u.ID, 1, []byte("other")); ok {
		t.Fatal("version 1 inserted twice")
	}
	if ok, _ := st.PutUserDEK(ctx, u.ID, 3, []byte("skip")); ok {
		t.Fatal("version gap accepted")
	}
	if ok, err := st.PutUserDEK(ctx, u.ID, 2, []byte("w2")); err != nil || !ok {
		t.Fatalf("rotate: %v %v", ok, err)
	}
	ver, w, err := st.ActiveUserDEK(ctx, u.ID)
	if err != nil || ver != 2 || string(w) != "w2" {
		t.Fatalf("active: %d %q %v", ver, w, err)
	}
	if old, err := st.UserDEK(ctx, u.ID, 1); err != nil || string(old) != "w1" {
		t.Fatalf("old version kept: %q %v", old, err)
	}
	if n, _ := st.CountUserDEKs(ctx); n != 2 {
		t.Fatalf("count %d", n)
	}

	now := time.Now().UTC().Truncate(time.Second)
	for i, e := range []keyd.UseLogEntry{
		{UserID: u.ID, ConnectorID: "c1", NodeID: "n1", Tool: "send_email", Purpose: "mcp_call", OK: true, At: now.Add(-100 * 24 * time.Hour)},
		{UserID: u.ID, ConnectorID: "c1", NodeID: "n1", Tool: "send_email", Purpose: "mcp_call", OK: true, At: now},
		{UserID: u.ID, ConnectorID: "c2", Tool: "x", Purpose: "mcp_call", OK: false, Code: "rate_limited", At: now},
	} {
		if err := st.AddUseLog(ctx, e); err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
	}
	all, err := st.ListUseLog(ctx, u.ID, "", 10)
	if err != nil || len(all) != 3 || all[0].ConnectorID != "c2" || all[0].OK || all[0].Code != "rate_limited" {
		t.Fatalf("all: %+v %v", all, err)
	}
	c1, _ := st.ListUseLog(ctx, u.ID, "c1", 10)
	if len(c1) != 2 || c1[0].NodeID != "n1" || c1[0].Tool != "send_email" {
		t.Fatalf("c1: %+v", c1)
	}
	if other, _ := st.ListUseLog(ctx, "someone-else", "", 10); len(other) != 0 {
		t.Fatalf("rows of another user: %+v", other)
	}
	n, err := st.PruneUseLog(ctx, now.Add(-90*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("prune: %d %v", n, err)
	}
}

func TestSQLite_KeydV1CountsAndHubSecretCAS(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "v1@example.com", "N", "hash")
	if err != nil {
		t.Fatal(err)
	}
	put := func(id string, blob []byte) {
		rec := connectors.Record{Connector: connectors.Connector{ID: id, UserID: u.ID, Type: "github", Label: id, Status: "connected"}, Blob: blob}
		if err := st.PutConnector(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	put("old", []byte{1, 9, 9})
	put("new", []byte{2, 9, 9})
	if n, err := st.CountV1Blobs(ctx); err != nil || n != 1 {
		t.Fatalf("v1 count: %d %v", n, err)
	}
	refs, err := st.ListV1Connectors(ctx, 10)
	if err != nil || len(refs) != 1 || refs[0].ID != "old" || refs[0].UserID != u.ID {
		t.Fatalf("v1 connectors: %+v %v", refs, err)
	}
	if ok, _ := st.NodeOwned(ctx, u.ID, "nope"); ok {
		t.Fatal("unknown node owned")
	}
}

func TestSQLite_KeydLeaseRegistry(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "kl@example.com", "N", "hash")
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(5 * time.Minute)
	if _, _, found, _ := st.GetLeaseMeta(ctx, u.ID, "c1"); found {
		t.Fatal("phantom lease")
	}
	if err := st.PutLeaseMeta(ctx, u.ID, "c1", exp, "browser"); err != nil {
		t.Fatal(err)
	}
	got, src, found, err := st.GetLeaseMeta(ctx, u.ID, "c1")
	if err != nil || !found || src != "browser" || got.Sub(exp) > time.Millisecond || exp.Sub(got) > time.Millisecond {
		t.Fatalf("get: %v %v %v %v", got, src, found, err)
	}
	if n, _ := st.CountLeaseMeta(ctx, time.Now()); n != 1 {
		t.Fatalf("count %d", n)
	}
	if n, _ := st.CountLeaseMeta(ctx, exp.Add(time.Second)); n != 0 {
		t.Fatalf("expired still counted: %d", n)
	}
	if err := st.DropLeaseMeta(ctx, u.ID, "c1"); err != nil {
		t.Fatal(err)
	}
	if _, _, found, _ := st.GetLeaseMeta(ctx, u.ID, "c1"); found {
		t.Fatal("lease survived drop")
	}
}
