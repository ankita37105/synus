package pg

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestPG_Pools(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "pool-a@example.com"), mkUser(t, s, "pool-b@example.com")
	mk := func(u string) contracts.Secret {
		sec, err := s.CreateSecret(ctx, contracts.Secret{UserID: u, Kind: "model", Label: "k",
			Meta: json.RawMessage(`{"storage":"hub"}`)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return sec
	}
	s1, s2 := mk(a.ID), mk(a.ID)
	tpm := 1000
	p, err := s.CreatePool(ctx, contracts.Pool{UserID: a.ID, Alias: "smart", Strategy: "latency", Members: []contracts.PoolMember{
		{SecretID: s1.ID, Model: "m1", Weight: 2, Enabled: true, TPMLimit: &tpm},
		{SecretID: s2.ID, Model: "m2", Enabled: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Members) != 2 || p.Members[0].TPMLimit == nil || *p.Members[0].TPMLimit != 1000 || p.CooldownS != 60 {
		t.Fatalf("pool = %+v", p)
	}
	if _, err := s.CreatePool(ctx, contracts.Pool{UserID: a.ID, Alias: "smart"}); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("dup alias: %v", err)
	}
	if _, err := s.GetPool(ctx, b.ID, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user: %v", err)
	}
	p.Alias, p.Members = "fast", p.Members[1:]
	up, err := s.UpdatePool(ctx, p)
	if err != nil || up.Alias != "fast" || len(up.Members) != 1 || up.Members[0].SecretID != s2.ID {
		t.Fatalf("update: %+v %v", up, err)
	}
	if _, err := s.DeleteSecret(ctx, a.ID, s2.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPoolByAlias(ctx, a.ID, "fast")
	if err != nil || len(got.Members) != 0 {
		t.Fatalf("members survived secret delete: %+v %v", got, err)
	}
	if err := s.DeletePool(ctx, a.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePool(ctx, a.ID, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}
