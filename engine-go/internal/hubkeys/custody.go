package hubkeys

import (
	"bytes"
	"context"
	"log"
	"time"
)

// PurposeHubKey is the keyd purpose of cloud-mode model keys.
const PurposeHubKey = "hubkey"

// Crypter wraps and unwraps hub-held model keys. The legacy implementation
// holds the master key in this process; the keyd implementation (package keyd)
// holds none. Unwrap returns upgrade (a re-encrypted blob) when the stored one
// is in an old format.
type Crypter interface {
	Wrap(ctx context.Context, userID, purpose, objectID string, plaintext, prev []byte) ([]byte, error)
	Unwrap(ctx context.Context, userID, purpose, objectID string, blob []byte) (plaintext, upgrade []byte, err error)
}

// legacyCrypter is the in-process v1 crypter (tests and the keyd fallback).
type legacyCrypter struct{ master []byte }

func (l legacyCrypter) Wrap(_ context.Context, userID, _, objectID string, pt, _ []byte) ([]byte, error) {
	return seal(l.master, userID, objectID, pt)
}

func (l legacyCrypter) Unwrap(_ context.Context, userID, _, objectID string, blob []byte) ([]byte, []byte, error) {
	pt, err := open(l.master, userID, objectID, blob)
	return pt, nil, err
}

// BlobUpgrader is implemented by stores that can replace a hub secret blob
// only if it is still the one that was read (compare-and-swap).
type BlobUpgrader interface {
	UpgradeHubSecret(ctx context.Context, userID, secretID string, oldBlob, newBlob []byte) (bool, error)
}

// V1Lister lists hub secrets whose blob is still in the v1 format.
type V1Lister interface {
	ListV1HubSecrets(ctx context.Context, limit int) ([][2]string, error)
}

// storeUpgrade writes the re-encrypted blob with a compare-and-swap when the
// store supports it (a concurrent Put of a new key must win).
func (v *vault) storeUpgrade(ctx context.Context, userID, secretID string, old, up []byte) {
	u, ok := v.blobs.(BlobUpgrader)
	if !ok {
		return
	}
	if _, err := u.UpgradeHubSecret(ctx, userID, secretID, old, up); err != nil {
		log.Printf("hubkeys: blob upgrade failed: %v", err)
	}
}

// UpgradeAll runs the lazy v1 -> v2 migration pass over hub-stored keys (about
// 20 per second) until nothing is left or ctx ends. It reports how many were
// upgraded. Safe to call repeatedly.
func UpgradeAll(ctx context.Context, svc Service) int {
	v, ok := svc.(*vault)
	if !ok {
		return 0
	}
	l, ok := v.blobs.(V1Lister)
	if !ok {
		return 0
	}
	refs, err := l.ListV1HubSecrets(ctx, 200)
	if err != nil || len(refs) == 0 {
		return 0
	}
	n := 0
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for _, ref := range refs {
		r := struct{ UserID, SecretID string }{ref[0], ref[1]}
		select {
		case <-ctx.Done():
			return n
		case <-t.C:
		}
		blob, err := v.blobs.GetHubSecret(ctx, r.UserID, r.SecretID)
		if err != nil || len(blob) == 0 || blob[0] != 1 {
			continue
		}
		_, up, err := v.crypto.Unwrap(ctx, r.UserID, PurposeHubKey, r.SecretID, blob)
		if err != nil || up == nil || bytes.Equal(up, blob) {
			continue
		}
		v.storeUpgrade(ctx, r.UserID, r.SecretID, blob, up)
		n++
	}
	return n
}
