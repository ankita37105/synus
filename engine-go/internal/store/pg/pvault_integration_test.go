package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// TestPG_PVaultSuite runs the shared Private Vault / account security
// conformance suite on Postgres (skipped unless SYNUS_TEST_DATABASE_URL is set;
// uses a throwaway schema). This is the check for the dialect rewrites in
// internal/store/pvsql (timestamptz, placeholders, UNSET/ISSET).
func TestPG_PVaultSuite(t *testing.T) {
	storetest.RunPVault(t, newTestStore(t))
}
