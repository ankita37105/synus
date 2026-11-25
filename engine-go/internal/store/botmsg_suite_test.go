package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_BotMsgSuite(t *testing.T) { storetest.RunBotMsg(t, newVaultStore(t)) }
