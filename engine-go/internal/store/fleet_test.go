package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_FleetSuite(t *testing.T) {
	storetest.RunFleet(t, newTestStore(t))
}
