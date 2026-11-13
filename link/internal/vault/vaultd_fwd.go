package vault

import (
	"context"
	"errors"
	"time"

	"github.com/synus/link/internal/vaultd"
)

// When synus-vaultd is installed, website logins live in its encrypted store and never in
// secrets/env.json. These helpers forward the three env operations to it; if the daemon is
// installed but unreachable the call fails (there is deliberately no plaintext fallback).

func vaultdCall(op string, args any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return vaultd.DefaultClient().Do(ctx, op, args, nil)
}

func putEnvVaultd(id, label string, meta EnvMeta, c EnvCreds) error {
	return vaultdCall("put_env", map[string]any{"id": id, "label": label, "site_url": meta.SiteURL,
		"username": c.Username, "password": c.Password, "extra": c.Extra})
}

func deleteEnvVaultd(id string) error {
	return vaultdCall("delete_env", map[string]any{"id": id})
}

// wipeVaultd asks the daemon to remove everything. A refusal (the caller's uid may not wipe)
// is not an error here: the host uninstaller wipes as root.
func wipeVaultd() {
	var ve *vaultd.Error
	if err := vaultdCall("wipe", map[string]any{}); err != nil && !errors.As(err, &ve) {
		return
	}
}
