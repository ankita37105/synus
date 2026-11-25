package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_TemplatesSuite(t *testing.T) { storetest.RunTemplates(t, newVaultStore(t)) }

func TestSQLite_PacksSuite(t *testing.T) { storetest.RunPacks(t, newVaultStore(t)) }
