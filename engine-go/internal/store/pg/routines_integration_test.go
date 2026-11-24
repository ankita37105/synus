package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// Phase 2 routines suite and migration 028. Skipped unless SYNUS_TEST_DATABASE_URL
// is set (see newTestStore).
func TestPG_RoutinesSuite(t *testing.T) { storetest.RunRoutines(t, newTestStore(t)) }
