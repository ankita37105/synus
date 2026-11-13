package hubkeys

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/keyd"
)

// keydVault builds a vault on a real keyd Server over the SQLite store; the
// legacy master (M1) is the one the v1 blobs were written with.
func keydVault(t *testing.T, st contracts.Store) (Service, *keyd.Server) {
	t.Helper()
	ikm := make([]byte, 32)
	_, _ = rand.Read(ikm)
	srv, err := keyd.NewServer(keyd.Options{
		Master: keyd.Master{IKM: ikm, M1: append([]byte(nil), master...), Mode: "file"},
		DB:     st.(keyd.DB), Isolation: "same_uid",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	svc, err := NewWithCrypter(st, keyd.NewCustody(keyd.LocalCaller{S: srv}))
	if err != nil {
		t.Fatal(err)
	}
	return svc, srv
}

func hubSecret(t *testing.T, st contracts.Store, uid, id string) {
	t.Helper()
	meta, _ := json.Marshal(map[string]any{"storage": "hub", "provider": "custom", "api_style": "openai_chat", "base_url": "http://x/v1", "default_model": "m"})
	if _, err := st.CreateSecret(context.Background(), contracts.Secret{ID: id, UserID: uid, Kind: "model", Label: id, Meta: meta}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestKeyd_V1BlobsReadableAndLazilyUpgraded(t *testing.T) {
	legacy, st := newVault(t) // v1 writer (master key in process)
	ctx := context.Background()
	a, b := mkUser(t, st, "a@example.com"), mkUser(t, st, "b@example.com")
	hubSecret(t, st, a, "k1")
	hubSecret(t, st, a, "k2")
	if err := legacy.Put(ctx, a, "k1", "sk-first-key"); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Put(ctx, a, "k2", "sk-second-key"); err != nil {
		t.Fatal(err)
	}
	blobs := st.(contracts.HubSecretStore)
	old, _ := blobs.GetHubSecret(ctx, a, "k1")
	if old[0] != 1 {
		t.Fatalf("legacy blob version %d", old[0])
	}

	svc, _ := keydVault(t, st)
	rev := svc.(Revealer)
	_, key, err := rev.Reveal(ctx, a, "k1")
	if err != nil || key != "sk-first-key" {
		t.Fatalf("v1 must stay readable through keyd: %q %v", key, err)
	}
	now, _ := blobs.GetHubSecret(ctx, a, "k1")
	if now[0] != 2 || strings.Contains(string(now), "sk-first") {
		t.Fatalf("not upgraded to v2: %x", now[0])
	}
	if _, key, err := rev.Reveal(ctx, a, "k1"); err != nil || key != "sk-first-key" {
		t.Fatalf("v2 read: %q %v", key, err)
	}

	// New writes are v2; the background pass upgrades what nobody read yet.
	if err := svc.Put(ctx, a, "k1", "sk-rotated"); err != nil {
		t.Fatal(err)
	}
	if nb, _ := blobs.GetHubSecret(ctx, a, "k1"); nb[0] != 2 {
		t.Fatal("Put through keyd must write v2")
	}
	if got := UpgradeAll(ctx, svc); got != 1 {
		t.Fatalf("UpgradeAll upgraded %d, want 1 (k2)", got)
	}
	if nb, _ := blobs.GetHubSecret(ctx, a, "k2"); nb[0] != 2 {
		t.Fatal("k2 still v1")
	}
	if _, key, err := rev.Reveal(ctx, a, "k2"); err != nil || key != "sk-second-key" {
		t.Fatalf("k2 after upgrade: %q %v", key, err)
	}
	if got := UpgradeAll(ctx, svc); got != 0 {
		t.Fatalf("second pass upgraded %d", got)
	}

	// A blob moved to another user's secret does not open (AAD binds the user).
	hubSecret(t, st, b, "k1b")
	stolen, _ := blobs.GetHubSecret(ctx, a, "k1")
	if err := blobs.PutHubSecret(ctx, b, "k1b", stolen); err != nil {
		t.Fatal(err)
	}
	if _, _, err := rev.Reveal(ctx, b, "k1b"); err == nil {
		t.Fatal("blob opened for another user")
	}
}

func TestKeyd_LostRaceKeepsNewKey(t *testing.T) {
	legacy, st := newVault(t)
	ctx := context.Background()
	a := mkUser(t, st, "a@example.com")
	hubSecret(t, st, a, "k1")
	_ = legacy.Put(ctx, a, "k1", "sk-old")
	blobs := st.(contracts.HubSecretStore)
	old, _ := blobs.GetHubSecret(ctx, a, "k1")

	svc, _ := keydVault(t, st)
	// The user replaces the key while an upgrade of the old blob is in flight:
	// the compare-and-swap must not write the stale re-encryption over it.
	if err := svc.Put(ctx, a, "k1", "sk-new"); err != nil {
		t.Fatal(err)
	}
	ok, err := st.(BlobUpgrader).UpgradeHubSecret(ctx, a, "k1", old, []byte{2, 2, 2})
	if err != nil || ok {
		t.Fatalf("stale upgrade applied: %v %v", ok, err)
	}
	if _, key, err := svc.(Revealer).Reveal(ctx, a, "k1"); err != nil || key != "sk-new" {
		t.Fatalf("new key lost: %q %v", key, err)
	}
}
