package pg

import (
	"context"

	"github.com/synus/hub/internal/contracts"
)

// AccountSec implements contracts.AccountSecProvider (see pvault.go).
func (s *Store) AccountSec(context.Context) (contracts.AccountSecStore, error) {
	return s.pvx(), nil
}
