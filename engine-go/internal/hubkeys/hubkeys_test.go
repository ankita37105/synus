package hubkeys

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
)

var master = []byte("0123456789abcdef0123456789abcdef")

func TestSealOpenRoundTrip(t *testing.T) {
	blob, err := seal(master, "u1", "s1", []byte("sk-plaintext-key"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte("plaintext")) {
		t.Fatal("blob contains plaintext")
	}
	got, err := open(master, "u1", "s1", blob)
	if err != nil || string(got) != "sk-plaintext-key" {
		t.Fatalf("%q %v", got, err)
	}
	// Per-secret random data key and nonces: same input gives different blobs.
	blob2, _ := seal(master, "u1", "s1", []byte("sk-plaintext-key"))
	if bytes.Equal(blob, blob2) {
		t.Fatal("blobs are deterministic")
	}
}

func TestOpenRejectsTamperAndWrongBinding(t *testing.T) {
	blob, _ := seal(master, "u1", "s1", []byte("secret"))
	if _, err := open(master, "u2", "s1", blob); err == nil {
		t.Error("wrong user AAD accepted")
	}
	if _, err := open(master, "u1", "s2", blob); err == nil {
		t.Error("wrong secret AAD accepted")
	}
	if _, err := open([]byte("another-master-key-another-master-key"), "u1", "s1", blob); err == nil {
		t.Error("wrong master key accepted")
	}
	// Flip every byte in turn: nothing may decrypt.
	for i := range blob {
		bad := append([]byte(nil), blob...)
		bad[i] ^= 0x01
		if _, err := open(master, "u1", "s1", bad); err == nil {
			t.Fatalf("tampered byte %d accepted", i)
		}
	}
	if _, err := open(master, "u1", "s1", blob[:len(blob)-1]); err == nil {
		t.Error("truncated blob accepted")
	}
	if _, err := open(master, "u1", "s1", nil); err == nil {
		t.Error("empty blob accepted")
	}
}

func newVault(t *testing.T) (Service, contracts.Store) {
	t.Helper()
	st, err := store.New(t.TempDir(), master)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc, err := New(st, master)
	if err != nil {
		t.Fatal(err)
	}
	return svc, st
}

func mkUser(t *testing.T, st contracts.Store, email string) string {
	t.Helper()
	u, err := st.CreateUser(context.Background(), email, email, "hash")
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func TestResolverEndToEnd(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"data":[{"id":"m1"},{"id":"m2"}]}`)
	}))
	defer ts.Close()
	svc, st := newVault(t)
	ctx := context.Background()
	a, b := mkUser(t, st, "a@example.com"), mkUser(t, st, "b@example.com")

	meta := func(m map[string]any) json.RawMessage { x, _ := json.Marshal(m); return x }
	// A node-stored model secret first: Default must skip it.
	if _, err := st.CreateSecret(ctx, contracts.Secret{ID: "node1", UserID: a, Kind: "model", Label: "n",
		Meta: meta(map[string]any{"provider": "openai"})}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := svc.Default(ctx, a); ok {
		t.Fatal("Default returned a node-stored secret")
	}
	if _, err := st.CreateSecret(ctx, contracts.Secret{ID: "hub1", UserID: a, Kind: "model", Label: "h",
		Meta: meta(map[string]any{"storage": "hub", "provider": "custom", "api_style": "openai_chat", "base_url": ts.URL + "/v1", "default_model": "m1"})}, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.Put(ctx, a, "hub1", "sk-live-KEY"); err != nil {
		t.Fatal(err)
	}
	if id, ok, err := svc.Default(ctx, a); err != nil || !ok || id != "hub1" {
		t.Fatalf("default %q %v %v", id, ok, err)
	}
	if _, ok, _ := svc.Default(ctx, b); ok {
		t.Fatal("other user has a default")
	}
	cl, model, err := svc.Client(ctx, a, "hub1")
	if err != nil || model != "m1" {
		t.Fatalf("%v %q", err, model)
	}
	models, err := cl.ListModels(ctx)
	if err != nil || len(models) != 2 || gotAuth != "Bearer sk-live-KEY" {
		t.Fatalf("%v %v auth=%q", models, err, gotAuth)
	}
	// Cached Models call then forget.
	if m, err := svc.Models(ctx, a, "hub1"); err != nil || len(m) != 2 {
		t.Fatalf("%v %v", m, err)
	}

	// Another user cannot resolve it; a node-stored secret is not resolvable.
	if _, _, err := svc.Client(ctx, b, "hub1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user: %v", err)
	}
	if _, _, err := svc.Client(ctx, a, "node1"); !errors.Is(err, ErrNotHubSecret) {
		t.Fatalf("node secret: %v", err)
	}
	// Put for someone else's secret fails and stores nothing.
	if err := svc.Put(ctx, b, "hub1", "x-key"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user put: %v", err)
	}

	// A blob copied to another secret id (same user) does not decrypt.
	if _, err := st.CreateSecret(ctx, contracts.Secret{ID: "hub2", UserID: a, Kind: "model", Label: "h2",
		Meta: meta(map[string]any{"storage": "hub", "provider": "openai"})}, nil); err != nil {
		t.Fatal(err)
	}
	blobs := st.(contracts.HubSecretStore)
	blob, _ := blobs.GetHubSecret(ctx, a, "hub1")
	if err := blobs.PutHubSecret(ctx, a, "hub2", blob); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Client(ctx, a, "hub2"); err == nil {
		t.Fatal("moved blob decrypted")
	}

	// openai without default_model falls back to a provider model.
	if err := svc.Put(ctx, a, "hub2", "sk-x"); err != nil {
		t.Fatal(err)
	}
	if _, model, err := svc.Client(ctx, a, "hub2"); err != nil || model == "" {
		t.Fatalf("fallback model %q %v", model, err)
	}

	// Deleting the secret removes the blob.
	if _, err := st.DeleteSecret(ctx, a, "hub1"); err != nil {
		t.Fatal(err)
	}
	if _, err := blobs.GetHubSecret(ctx, a, "hub1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("blob survived delete: %v", err)
	}
}

func TestPutRejectsEmpty(t *testing.T) {
	svc, _ := newVault(t)
	if err := svc.Put(context.Background(), "u", "s", "  "); err == nil {
		t.Fatal("empty key accepted")
	}
}
