package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_MemorySuite(t *testing.T) {
	needFTS5(t)
	storetest.RunMemory(t, newTestStore(t))
}
