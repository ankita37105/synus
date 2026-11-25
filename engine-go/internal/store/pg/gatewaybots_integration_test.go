package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestPG_GatewayBotsSuite(t *testing.T) { storetest.RunGatewayBots(t, newTestStore(t)) }
