package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// Shared conformance suites for migrations 012 (pools) and 015/020 (keyd). Skipped
// unless SYNUS_TEST_DATABASE_URL is set (see newTestStore).
func TestPG_PoolsSuite(t *testing.T) { storetest.RunPools(t, newTestStore(t)) }
func TestPG_KeydSuite(t *testing.T)  { storetest.RunKeyd(t, newTestStore(t)) }
