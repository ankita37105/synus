package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_TaskDismissSuite(t *testing.T) { storetest.RunTaskDismiss(t, newVaultStore(t)) }
