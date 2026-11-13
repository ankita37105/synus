package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestPoolsCRUD(t *testing.T) {
	base, err := New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	st := base.(interface {
		contracts.Store
		contracts.PoolStore
	})
	ctx := context.Background()
	a, _ := st.CreateUser(ctx, "a@example.com", "A", "h")
	b, _ := st.CreateUser(ctx, "b@example.com", "B", "h")
	mk := func(u string) contracts.Secret {
		s, err := st.CreateSecret(ctx, contracts.Secret{UserID: u, Kind: "model", Label: "k", Meta: json.RawMessage(`{"storage":"hub"}`)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s1, s2 := mk(a.ID), mk(a.ID)
	rpm := 30
	p, err := st.CreatePool(ctx, contracts.Pool{UserID: a.ID, Alias: "smart", Strategy: "weighted", Members: []contracts.PoolMember{
		{SecretID: s1.ID, Model: "m1", Weight: 3, Enabled: true, RPMLimit: &rpm},
		{SecretID: s2.ID, Model: "m2", Priority: 1, Enabled: false},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if p.AllowedFails != 3 || p.CooldownS != 60 || len(p.Members) != 2 || p.Members[0].Weight != 3 || p.Members[0].RPMLimit == nil || *p.Members[0].RPMLimit != 30 || p.Members[1].Enabled {
		t.Fatalf("pool = %+v", p)
	}
	if _, err := st.CreatePool(ctx, contracts.Pool{UserID: a.ID, Alias: "smart"}); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("dup alias: %v", err)
	}
	if _, err := st.CreatePool(ctx, contracts.Pool{UserID: b.ID, Alias: "smart"}); err != nil {
		t.Fatalf("same alias other user: %v", err)
	}
	got, err := st.GetPoolByAlias(ctx, a.ID, "smart")
	if err != nil || got.ID != p.ID {
		t.Fatalf("by alias: %v %v", got, err)
	}
	if _, err := st.GetPool(ctx, b.ID, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user get: %v", err)
	}
	p.Alias, p.Members = "fast", p.Members[:1]
	up, err := st.UpdatePool(ctx, p)
	if err != nil || up.Alias != "fast" || len(up.Members) != 1 {
		t.Fatalf("update: %+v %v", up, err)
	}
	if _, err := st.UpdatePool(ctx, contracts.Pool{ID: "nope", UserID: a.ID, Alias: "zz"}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	// Deleting a secret removes its members.
	if _, err := st.DeleteSecret(ctx, a.ID, s1.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetPool(ctx, a.ID, p.ID)
	if len(got.Members) != 0 {
		t.Fatalf("members survived secret delete: %+v", got.Members)
	}
	list, err := st.ListPools(ctx, a.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if err := st.DeletePool(ctx, b.ID, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user delete: %v", err)
	}
	if err := st.DeletePool(ctx, a.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPool(ctx, a.ID, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}
