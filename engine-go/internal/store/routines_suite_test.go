package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_RoutinesSuite(t *testing.T) { storetest.RunRoutines(t, newVaultStore(t)) }
