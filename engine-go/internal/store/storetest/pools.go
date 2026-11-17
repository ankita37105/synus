package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// PoolsStore is what RunPools needs.
type PoolsStore interface {
	contracts.Store
	contracts.PoolStore
}

// RunPools runs the model-pool persistence suite (migration 012 on Postgres)
// against st: CRUD, alias uniqueness per user, member order/limits/booleans,
// cascades from secrets and users.
func RunPools(t *testing.T, st PoolsStore) {
	ctx := context.Background()
	var seq atomic.Int64
	user := func(t *testing.T) string {
		t.Helper()
		u, err := st.CreateUser(ctx, fmt.Sprintf("pool-%d-%d@example.com", time.Now().UnixNano(), seq.Add(1)), "N", "hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	secret := func(t *testing.T, uid string) string {
		t.Helper()
		s, err := st.CreateSecret(ctx, contracts.Secret{UserID: uid, Kind: "model", Label: "k",
			Meta: json.RawMessage(`{"storage":"hub"}`)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}

	t.Run("CRUD", func(t *testing.T) {
		a, b := user(t), user(t)
		s1, s2, s3 := secret(t, a), secret(t, a), secret(t, a)
		rpm, tpm := 30, 9000
		p, err := st.CreatePool(ctx, contracts.Pool{UserID: a, Alias: "smart", Strategy: "weighted", Members: []contracts.PoolMember{
			{SecretID: s2, Model: "m2", Weight: 3, Priority: 1, Enabled: false},
			{SecretID: s1, Model: "m1", Weight: 2, Enabled: true, RPMLimit: &rpm, TPMLimit: &tpm},
			{SecretID: s3, Model: "m3", Enabled: true},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if p.ID == "" || p.AllowedFails != 3 || p.CooldownS != 60 || p.CreatedAt.IsZero() || len(p.Members) != 3 {
			t.Fatalf("pool = %+v", p)
		}
		// member order is insertion order; booleans and nullable limits round-trip
		if p.Members[0].SecretID != s2 || p.Members[0].Enabled || p.Members[0].RPMLimit != nil || p.Members[0].Priority != 1 || p.Members[0].Weight != 3 {
			t.Fatalf("member0 = %+v", p.Members[0])
		}
		if m := p.Members[1]; m.SecretID != s1 || !m.Enabled || m.RPMLimit == nil || *m.RPMLimit != 30 || m.TPMLimit == nil || *m.TPMLimit != 9000 {
			t.Fatalf("member1 = %+v", m)
		}
		if _, err := st.CreatePool(ctx, contracts.Pool{UserID: a, Alias: "smart"}); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("dup alias: %v", err)
		}
		if _, err := st.CreatePool(ctx, contracts.Pool{UserID: b, Alias: "smart"}); err != nil {
			t.Fatalf("same alias, other user: %v", err)
		}
		if got, err := st.GetPoolByAlias(ctx, a, "smart"); err != nil || got.ID != p.ID {
			t.Fatalf("by alias: %+v %v", got, err)
		}
		if _, err := st.GetPool(ctx, b, p.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("cross-user get: %v", err)
		}
		if _, err := st.GetPoolByAlias(ctx, a, "nope"); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("missing alias: %v", err)
		}
		q, err := st.CreatePool(ctx, contracts.Pool{UserID: a, Alias: "other"})
		if err != nil || q.Members == nil || len(q.Members) != 0 {
			t.Fatalf("empty pool: %+v %v", q, err)
		}
		// rename onto an existing alias conflicts; a real update replaces members
		q.Alias = "smart"
		if _, err := st.UpdatePool(ctx, q); !errors.Is(err, contracts.ErrConflict) {
			t.Fatalf("rename onto taken alias: %v", err)
		}
		p.Alias, p.Members = "fast", p.Members[1:2]
		up, err := st.UpdatePool(ctx, p)
		if err != nil || up.Alias != "fast" || len(up.Members) != 1 || up.Members[0].SecretID != s1 {
			t.Fatalf("update: %+v %v", up, err)
		}
		if _, err := st.UpdatePool(ctx, contracts.Pool{ID: "nope", UserID: a, Alias: "zz"}); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("update missing: %v", err)
		}
		if _, err := st.UpdatePool(ctx, contracts.Pool{ID: p.ID, UserID: b, Alias: "zz"}); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("update cross-user: %v", err)
		}
		list, err := st.ListPools(ctx, a)
		if err != nil || len(list) != 2 {
			t.Fatalf("list: %+v %v", list, err)
		}
		if other, err := st.ListPools(ctx, user(t)); err != nil || len(other) != 0 {
			t.Fatalf("list of fresh user: %+v %v", other, err)
		}
		// deleting a secret drops it from pools
		if _, err := st.DeleteSecret(ctx, a, s1); err != nil {
			t.Fatal(err)
		}
		if got, err := st.GetPool(ctx, a, p.ID); err != nil || len(got.Members) != 0 {
			t.Fatalf("members survived secret delete: %+v %v", got, err)
		}
		if err := st.DeletePool(ctx, b, p.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("cross-user delete: %v", err)
		}
		if err := st.DeletePool(ctx, a, p.ID); err != nil {
			t.Fatal(err)
		}
		if err := st.DeletePool(ctx, a, p.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("second delete: %v", err)
		}
	})

	t.Run("DeleteUserRemovesPools", func(t *testing.T) {
		du, ok := st.(interface {
			DeleteUserData(ctx context.Context, userID string) error
		})
		if !ok {
			t.Skip("store has no DeleteUserData")
		}
		a := user(t)
		s1 := secret(t, a)
		p, err := st.CreatePool(ctx, contracts.Pool{UserID: a, Alias: "gone", Members: []contracts.PoolMember{{SecretID: s1, Model: "m", Enabled: true}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := du.DeleteUserData(ctx, a); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetPool(ctx, a, p.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("pool survived its user: %v", err)
		}
	})
}
