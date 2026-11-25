package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// Skipped unless SYNUS_TEST_DATABASE_URL is set (see newTestStore).
func TestPG_BotRulesSuite(t *testing.T) { storetest.RunBotRules(t, newTestStore(t)) }
