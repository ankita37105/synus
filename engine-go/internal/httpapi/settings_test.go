package httpapi

import (
	"context"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
)

func TestSettingsRoutes(t *testing.T) {
	r := newRealHarness(t)
	tok := r.register("s@example.com")
	other := r.register("t@example.com")

	m := decode(t, r.call("GET", "/api/me/settings", tok, nil))
	if m["auto_update_servers"] != true {
		t.Fatalf("default = %v", m)
	}
	if rec := r.call("PATCH", "/api/me/settings", tok, map[string]any{}); rec.Code != 400 {
		t.Fatalf("empty patch = %d", rec.Code)
	}
	rec := r.call("PATCH", "/api/me/settings", tok, map[string]any{"auto_update_servers": false})
	if rec.Code != 200 || decode(t, rec)["auto_update_servers"] != false {
		t.Fatalf("patch = %d %s", rec.Code, rec.Body.String())
	}
	if decode(t, r.call("GET", "/api/me/settings", tok, nil))["auto_update_servers"] != false {
		t.Fatal("not persisted")
	}
	if decode(t, r.call("GET", "/api/me/settings", other, nil))["auto_update_servers"] != true {
		t.Fatal("leaked to another user")
	}
	if rec := r.call("GET", "/api/me/settings", "", nil); rec.Code != 401 {
		t.Fatalf("unauthenticated = %d", rec.Code)
	}
}

func TestAutoUpdateSettingFeedsScheduler(t *testing.T) {
	st, err := store.New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "u@example.com", "U", "hash")
	if err != nil {
		t.Fatal(err)
	}
	s := newUserSettings(st)
	if on, err := s.AutoUpdate(ctx, u.ID); err != nil || !on {
		t.Fatalf("default = %v %v", on, err)
	}
	if err := s.save(ctx, u.ID, contracts.UserSettings{AutoUpdateServers: false}); err != nil {
		t.Fatal(err)
	}
	if on, _ := s.AutoUpdate(ctx, u.ID); on {
		t.Fatal("setting not honoured")
	}
	// A fresh cache reads the persisted value.
	if on, _ := newUserSettings(st).AutoUpdate(ctx, u.ID); on {
		t.Fatal("not persisted")
	}
}
