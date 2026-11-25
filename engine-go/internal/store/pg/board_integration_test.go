package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestPG_BoardSuite(t *testing.T) { storetest.RunBoard(t, newTestStore(t)) }
