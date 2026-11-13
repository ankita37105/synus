package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// TestSQLite_PVaultSuite runs the shared Private Vault / account security
// conformance suite on SQLite (Postgres runs the same suite in pg).
func TestSQLite_PVaultSuite(t *testing.T) {
	storetest.RunPVault(t, newVaultStore(t))
}
