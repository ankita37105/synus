package pg

// pvault.go exposes the Private Vault and account security tables (migrations
// 013 and 014) through contracts.PVaultProvider / AccountSecProvider. The query
// layer is shared with SQLite: internal/store/pvsql runs over the pool via the
// pgx stdlib adapter.

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store/pvsql"
)

var (
	_ contracts.PVaultProvider     = (*Store)(nil)
	_ contracts.AccountSecProvider = (*Store)(nil)
)

var pvxByStore sync.Map // *Store -> *pvsql.X

func (s *Store) pvx() *pvsql.X {
	if v, ok := pvxByStore.Load(s); ok {
		return v.(*pvsql.X)
	}
	x := pvsql.New(stdlib.OpenDBFromPool(s.pool), true)
	actual, _ := pvxByStore.LoadOrStore(s, x)
	return actual.(*pvsql.X)
}

// PVault implements contracts.PVaultProvider.
func (s *Store) PVault(context.Context) (contracts.PVaultStore, error) { return s.pvx(), nil }
