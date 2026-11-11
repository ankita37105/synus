package orch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/store/pg"
)

// newPGEnv is newEnv on Postgres, in a throw-away schema that is dropped on
// cleanup. Skipped unless SYNUS_TEST_DATABASE_URL is set.
func newPGEnv(t *testing.T) *env {
	t.Helper()
	base := os.Getenv("SYNUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("SYNUS_TEST_DATABASE_URL not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	schema := "t_" + hex.EncodeToString(rnd[:])
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	_, _ = admin.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector SCHEMA public`)
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	t.Cleanup(func() { // registered first, so it runs after the store is closed
		_, _ = admin.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		admin.Close(ctx)
	})
	st, err := pg.Open(ctx, u.String())
	if err != nil {
		t.Fatalf("pg.Open: %v", err)
	}
	return newEnvWith(t, st)
}

func TestPG_ProjectLockQueuesAndStartsNext(t *testing.T) { scenarioLockQueue(t, newPGEnv(t)) }
func TestPG_AutoPicksLeastLoadedHealthy(t *testing.T)    { scenarioAutoPick(t, newPGEnv(t)) }
func TestPG_BuildContext(t *testing.T)                   { scenarioBuildContext(t, newPGEnv(t)) }
func TestPG_DelegateResultRelay(t *testing.T)            { scenarioResultRelay(t, newPGEnv(t)) }
func TestPG_DelegateChildLimit(t *testing.T)             { scenarioChildLimit(t, newPGEnv(t)) }
func TestPG_DelegateProjectRules(t *testing.T)           { scenarioProjectRules(t, newPGEnv(t)) }
func TestPG_ResolvePinning(t *testing.T)                 { scenarioPinning(t, newPGEnv(t)) }
