package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestPG_TaskDismissSuite(t *testing.T) { storetest.RunTaskDismiss(t, newTestStore(t)) }
