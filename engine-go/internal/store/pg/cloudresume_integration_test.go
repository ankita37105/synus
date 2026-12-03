package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

func TestPG_CloudResumeSuite(t *testing.T) { storetest.RunCloudResume(t, newTestStore(t)) }
