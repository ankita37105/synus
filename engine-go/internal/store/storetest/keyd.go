package storetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/keyd"
)

// KeydStore is what RunKeyd needs.
type KeydStore interface {
	contracts.Store
	connectors.Store
	keyd.DB
	keyd.LeaseRegistry
}

// RunKeyd runs the synus-keyd persistence suite (migrations 015 and 020 on
// Postgres): per-user DEK versions, the connector use log, v1 blob counting and
// the lease registry.
func RunKeyd(t *testing.T, st KeydStore) {
	ctx := context.Background()
	var seq atomic.Int64
	user := func(t *testing.T) string {
		t.Helper()
		u, err := st.CreateUser(ctx, fmt.Sprintf("kd-%d-%d@example.com", time.Now().UnixNano(), seq.Add(1)), "N", "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}

	t.Run("DEKVersions", func(t *testing.T) {
		u := user(t)
		if _, _, err := st.ActiveUserDEK(ctx, u); !errors.Is(err, keyd.ErrNoDEK) {
			t.Fatalf("no key yet: %v", err)
		}
		if _, err := st.UserDEK(ctx, u, 1); !errors.Is(err, keyd.ErrNoDEK) {
			t.Fatalf("no key v1 yet: %v", err)
		}
		before, _ := st.CountUserDEKs(ctx)
		if ok, err := st.PutUserDEK(ctx, u, 1, []byte("w1")); err != nil || !ok {
			t.Fatalf("first key: %v %v", ok, err)
		}
		if ok, _ := st.PutUserDEK(ctx, u, 1, []byte("other")); ok {
			t.Fatal("version 1 inserted twice")
		}
		if ok, _ := st.PutUserDEK(ctx, u, 3, []byte("skip")); ok {
			t.Fatal("version gap accepted")
		}
		if ok, err := st.PutUserDEK(ctx, u, 2, []byte("w2")); err != nil || !ok {
			t.Fatalf("rotate: %v %v", ok, err)
		}
		ver, w, err := st.ActiveUserDEK(ctx, u)
		if err != nil || ver != 2 || string(w) != "w2" {
			t.Fatalf("active: %d %q %v", ver, w, err)
		}
		if old, err := st.UserDEK(ctx, u, 1); err != nil || string(old) != "w1" {
			t.Fatalf("old version kept: %q %v", old, err)
		}
		if n, _ := st.CountUserDEKs(ctx); n != before+2 {
			t.Fatalf("count %d, want %d", n, before+2)
		}
	})

	t.Run("DEKRace", func(t *testing.T) {
		u := user(t)
		race := func(ver int) int {
			var wins atomic.Int64
			var wg sync.WaitGroup
			for i := 0; i < 6; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					ok, err := st.PutUserDEK(ctx, u, ver, []byte(fmt.Sprintf("w%d-%d", ver, i)))
					if err == nil && ok {
						wins.Add(1)
					}
				}(i)
			}
			wg.Wait()
			return int(wins.Load())
		}
		if n := race(1); n != 1 {
			t.Fatalf("%d winners for v1", n)
		}
		if n := race(2); n != 1 {
			t.Fatalf("%d winners for v2", n)
		}
		if ver, _, err := st.ActiveUserDEK(ctx, u); err != nil || ver != 2 {
			t.Fatalf("active after races: %d %v", ver, err)
		}
	})

	t.Run("UseLog", func(t *testing.T) {
		u, other := user(t), user(t)
		now := time.Now().UTC().Truncate(time.Second)
		for i, e := range []keyd.UseLogEntry{
			{UserID: u, ConnectorID: "c1", NodeID: "n1", Tool: "send_email", Purpose: "mcp_call", TaskID: "t1", OK: true, At: now.Add(-100 * 24 * time.Hour)},
			{UserID: u, ConnectorID: "c1", NodeID: "n1", Tool: "send_email", Purpose: "mcp_call", OK: true, At: now},
			{UserID: u, ConnectorID: "c2", Tool: "x", Purpose: "mcp_call", OK: false, Code: "rate_limited", At: now},
			{UserID: other, ConnectorID: "c1", Purpose: "mcp_call", OK: true, At: now},
		} {
			if err := st.AddUseLog(ctx, e); err != nil {
				t.Fatalf("row %d: %v", i, err)
			}
		}
		if err := st.AddUseLog(ctx, keyd.UseLogEntry{UserID: u, ConnectorID: "c3", Purpose: "lease_put", OK: true}); err != nil { // zero At = now
			t.Fatal(err)
		}
		all, err := st.ListUseLog(ctx, u, "", 10)
		if err != nil || len(all) != 4 || all[0].ConnectorID != "c3" || all[0].At.IsZero() || all[1].ConnectorID != "c2" || all[1].OK || all[1].Code != "rate_limited" || all[0].ID <= all[1].ID {
			t.Fatalf("all: %+v %v", all, err)
		}
		if !all[2].At.Equal(now) || all[2].At.Location() != time.UTC {
			t.Fatalf("timestamp round trip: %v vs %v", all[2].At, now)
		}
		c1, _ := st.ListUseLog(ctx, u, "c1", 10)
		if len(c1) != 2 || c1[0].NodeID != "n1" || c1[0].Tool != "send_email" || c1[1].TaskID != "t1" {
			t.Fatalf("c1: %+v", c1)
		}
		if lim, _ := st.ListUseLog(ctx, u, "", 2); len(lim) != 2 {
			t.Fatalf("limit: %+v", lim)
		}
		n, err := st.PruneUseLog(ctx, now.Add(-90*24*time.Hour))
		if err != nil || n < 1 {
			t.Fatalf("prune: %d %v", n, err)
		}
		if rest, _ := st.ListUseLog(ctx, u, "", 10); len(rest) != 3 {
			t.Fatalf("after prune: %+v", rest)
		}
	})

	t.Run("V1BlobsAndNodeOwned", func(t *testing.T) {
		u := user(t)
		put := func(id string, blob []byte) {
			rec := connectors.Record{Connector: connectors.Connector{ID: id, UserID: u, Type: "github", Label: id, Status: "connected"}, Blob: blob}
			if err := st.PutConnector(ctx, rec); err != nil {
				t.Fatal(err)
			}
		}
		base, _ := st.CountV1Blobs(ctx)
		put("old", []byte{1, 9, 9})
		put("new", []byte{2, 9, 9})
		if n, err := st.CountV1Blobs(ctx); err != nil || n != base+1 {
			t.Fatalf("v1 count: %d (base %d) %v", n, base, err)
		}
		refs, err := st.ListV1Connectors(ctx, 1000)
		found := false
		for _, r := range refs {
			if r.UserID == u && r.ID == "old" {
				found = true
			}
			if r.UserID == u && r.ID == "new" {
				t.Fatal("v2 blob listed as v1")
			}
		}
		if err != nil || !found {
			t.Fatalf("v1 connectors: %+v %v", refs, err)
		}
		if ok, err := st.NodeOwned(ctx, u, "nope"); err != nil || ok {
			t.Fatalf("unknown node owned: %v %v", ok, err)
		}
		n, err := st.CreateNode(ctx, contracts.Node{UserID: u, Name: "n", Status: contracts.NodeStatusOnline, PubKey: "pk-" + u})
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := st.NodeOwned(ctx, u, n.ID); err != nil || !ok {
			t.Fatalf("own node: %v %v", ok, err)
		}
		if ok, _ := st.NodeOwned(ctx, user(t), n.ID); ok {
			t.Fatal("node owned by another user")
		}
	})

	t.Run("LeaseRegistry", func(t *testing.T) {
		u := user(t)
		exp := time.Now().Add(5 * time.Minute)
		if _, _, found, err := st.GetLeaseMeta(ctx, u, "c1"); err != nil || found {
			t.Fatalf("phantom lease: %v %v", found, err)
		}
		if err := st.PutLeaseMeta(ctx, u, "c1", exp, "browser"); err != nil {
			t.Fatal(err)
		}
		got, src, found, err := st.GetLeaseMeta(ctx, u, "c1")
		if err != nil || !found || src != "browser" || got.Sub(exp) > time.Millisecond || exp.Sub(got) > time.Millisecond {
			t.Fatalf("get: %v %v %v %v", got, src, found, err)
		}
		exp2 := exp.Add(time.Minute)
		if err := st.PutLeaseMeta(ctx, u, "c1", exp2, "node"); err != nil { // upsert
			t.Fatal(err)
		}
		if got, src, _, _ := st.GetLeaseMeta(ctx, u, "c1"); src != "node" || got.Sub(exp2) > time.Millisecond || exp2.Sub(got) > time.Millisecond {
			t.Fatalf("upsert: %v %v", got, src)
		}
		if n, err := st.CountLeaseMeta(ctx, time.Now()); err != nil || n < 1 {
			t.Fatalf("count live: %d %v", n, err)
		}
		if err := st.DropLeaseMeta(ctx, u, "c1"); err != nil {
			t.Fatal(err)
		}
		if _, _, found, _ := st.GetLeaseMeta(ctx, u, "c1"); found {
			t.Fatal("lease survived drop")
		}
	})

	t.Run("DeleteUserRemovesKeydRows", func(t *testing.T) {
		du, ok := st.(interface {
			DeleteUserData(ctx context.Context, userID string) error
		})
		if !ok {
			t.Skip("store has no DeleteUserData")
		}
		u := user(t)
		_, _ = st.PutUserDEK(ctx, u, 1, []byte("w"))
		_ = st.AddUseLog(ctx, keyd.UseLogEntry{UserID: u, ConnectorID: "c", Purpose: "mcp_call", OK: true})
		_ = st.PutLeaseMeta(ctx, u, "c", time.Now().Add(time.Minute), "browser")
		if err := du.DeleteUserData(ctx, u); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ActiveUserDEK(ctx, u); !errors.Is(err, keyd.ErrNoDEK) {
			t.Fatalf("DEK survived user: %v", err)
		}
		if l, _ := st.ListUseLog(ctx, u, "", 10); len(l) != 0 {
			t.Fatalf("use log survived user: %+v", l)
		}
		if _, _, found, _ := st.GetLeaseMeta(ctx, u, "c"); found {
			t.Fatal("lease survived user")
		}
	})
}
