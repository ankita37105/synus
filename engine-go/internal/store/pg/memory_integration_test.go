package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// Skipped unless SYNUS_TEST_DATABASE_URL is set (see newTestStore). Covers
// whichever embedding mode the migration picked (halfvec when pgvector is
// installed, bytea otherwise).
func TestPG_MemorySuite(t *testing.T) {
	storetest.RunMemory(t, newTestStore(t))
}
