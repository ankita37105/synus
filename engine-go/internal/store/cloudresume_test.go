package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_CloudResumeSuite(t *testing.T) { storetest.RunCloudResume(t, newVaultStore(t)) }
