package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_ProjectsSuite(t *testing.T) {
	storetest.RunProjects(t, newVaultStore(t))
}
