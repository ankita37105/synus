package store

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestSQLite_GatewayBotsSuite(t *testing.T) { storetest.RunGatewayBots(t, newVaultStore(t)) }
