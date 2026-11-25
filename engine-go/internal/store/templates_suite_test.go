package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_TemplatesSuite(t *testing.T) { storetest.RunTemplates(t, newVaultStore(t)) }
