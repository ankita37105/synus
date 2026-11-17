package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// TestSQLite_PoolsSuite runs the shared model-pool suite (Postgres runs the same one in pg).
func TestSQLite_PoolsSuite(t *testing.T) { storetest.RunPools(t, newTestStore(t)) }

// TestSQLite_KeydSuite runs the shared synus-keyd persistence suite (Postgres runs the same one in pg).
func TestSQLite_KeydSuite(t *testing.T) { storetest.RunKeyd(t, newTestStore(t)) }
