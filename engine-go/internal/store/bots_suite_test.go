package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_BotsSuite(t *testing.T) { storetest.RunBots(t, newVaultStore(t)) }
