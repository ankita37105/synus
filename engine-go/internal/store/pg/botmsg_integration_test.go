package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// Phase 3 bot messaging suite (migration 029). Skipped unless
// SYNUS_TEST_DATABASE_URL is set (see newTestStore).
func TestPG_BotMsgSuite(t *testing.T) { storetest.RunBotMsg(t, newTestStore(t)) }
