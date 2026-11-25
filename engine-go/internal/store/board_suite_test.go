package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_BoardSuite(t *testing.T) { storetest.RunBoard(t, newVaultStore(t)) }
