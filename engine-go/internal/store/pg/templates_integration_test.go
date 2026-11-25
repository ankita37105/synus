package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// Bot templates suite. Skipped unless SYNUS_TEST_DATABASE_URL is set.
func TestPG_TemplatesSuite(t *testing.T) { storetest.RunTemplates(t, newTestStore(t)) }

func TestPG_PacksSuite(t *testing.T) { storetest.RunPacks(t, newTestStore(t)) }
