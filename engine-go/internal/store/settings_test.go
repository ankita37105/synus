package store

import (
	"context"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestUserSettingsRoundTrip(t *testing.T) {
	base, err := New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	st := base.(contracts.Store).(interface {
		contracts.Store
		contracts.UserSettingsStore
	})
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "a@example.com", "A", "hash")
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetUserSettings(ctx, u.ID)
	if err != nil || !got.AutoUpdateServers {
		t.Fatalf("default = %+v %v", got, err)
	}
	if err := st.SaveUserSettings(ctx, u.ID, contracts.UserSettings{}); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.GetUserSettings(ctx, u.ID); got.AutoUpdateServers {
		t.Fatal("expected off")
	}
	if err := st.SaveUserSettings(ctx, u.ID, contracts.UserSettings{AutoUpdateServers: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.GetUserSettings(ctx, u.ID); !got.AutoUpdateServers {
		t.Fatal("expected on")
	}
}
