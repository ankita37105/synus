package store

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// A control.db created before the "hub" key wrap kind has the old CHECK on
// pv_keywraps. The next start rebuilds the table, keeps every row and accepts "hub".
func TestPVaultOldKeywrapSchemaUpgrades(t *testing.T) {
	k := newPVKit(t)
	k.setup()
	ctx := context.Background()
	db, err := k.s.adb(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Put the old schema back (same rows), then forget the in-process "schema applied" marker.
	for _, q := range []string{
		`ALTER TABLE pv_keywraps RENAME TO pv_keywraps_new`,
		`CREATE TABLE pv_keywraps(
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('passphrase','passkey','recovery','node')),
  label TEXT NOT NULL DEFAULT '', params TEXT NOT NULL DEFAULT '{}', wrapped_uvk TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, id))`,
		`INSERT INTO pv_keywraps SELECT * FROM pv_keywraps_new`,
		`DROP TABLE pv_keywraps_new`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.st.PVPutKeywrap(ctx, k.uid, contracts.PVKeywrap{ID: pvID(), Kind: "hub", Params: "{}", WrappedUVK: "x", CreatedAt: k.now}); err == nil {
		t.Fatal("the old CHECK should refuse a hub wrap before the upgrade")
	}
	pvaultSchemaDone.Delete(k.s)
	st, err := k.s.PVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PVPutKeywrap(ctx, k.uid, contracts.PVKeywrap{ID: pvID(), Kind: "hub", Params: "{}", WrappedUVK: "sealed", CreatedAt: k.now}); err != nil {
		t.Fatalf("hub wrap after upgrade: %v", err)
	}
	wraps, err := st.PVListKeywraps(ctx, k.uid)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	for _, w := range wraps {
		kinds = append(kinds, w.Kind)
	}
	sort.Strings(kinds) // same created_at: the list order between them is not fixed
	if got := strings.Join(kinds, ","); got != "hub,passphrase" {
		t.Fatalf("wraps after upgrade: %s", got)
	}
	// Running the upgrade again changes nothing.
	pvaultSchemaDone.Delete(k.s)
	if _, err := k.s.PVault(ctx); err != nil {
		t.Fatal(err)
	}
}
