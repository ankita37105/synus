package pg

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestPG_HubSecretBlobs(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "hubsec-a@example.com"), mkUser(t, s, "hubsec-b@example.com")
	sec, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, Kind: "model", Label: "hub",
		Meta: json.RawMessage(`{"storage":"hub","provider":"openai"}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetHubSecret(ctx, a.ID, sec.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("get before put: %v", err)
	}
	if err := s.PutHubSecret(ctx, b.ID, sec.ID, []byte("x")); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user put: %v", err)
	}
	if err := s.PutHubSecret(ctx, a.ID, sec.ID, []byte("blob-1")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutHubSecret(ctx, a.ID, sec.ID, []byte("blob-2")); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetHubSecret(ctx, a.ID, sec.ID)
	if err != nil || string(got) != "blob-2" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := s.GetHubSecret(ctx, b.ID, sec.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user get: %v", err)
	}
	if _, err := s.DeleteSecret(ctx, a.ID, sec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetHubSecret(ctx, a.ID, sec.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("blob survived delete: %v", err)
	}
}
