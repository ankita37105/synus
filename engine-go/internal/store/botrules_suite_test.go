package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_BotRulesSuite(t *testing.T) { storetest.RunBotRules(t, newVaultStore(t)) }
