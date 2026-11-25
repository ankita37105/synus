package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valkey-io/valkey-go"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/jobs"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/store/pg"
	syncpkg "github.com/synus/hub/internal/sync"
)

// databaseURL returns the Postgres URL from SYNUS_DATABASE_URL, falling back to
// the conventional DATABASE_URL. Empty means "use SQLite".
func databaseURL() string {
	return strings.TrimSpace(envcfg.GetDefault("SYNUS_DATABASE_URL", getenvTrim("DATABASE_URL")))
}

// valkeyURL returns the Valkey/Redis URL from SYNUS_VALKEY_URL, falling back to
// VALKEY_URL. Empty means "no Valkey" (in-process fan-out and rate limiting).
func valkeyURL() string {
	return strings.TrimSpace(envcfg.GetDefault("SYNUS_VALKEY_URL", getenvTrim("VALKEY_URL")))
}

// Backend names, used in logs and tests.
const (
	backendSQLite   = "sqlite"
	backendPostgres = "postgres"
)

// chooseBackend decides the datastore from configuration alone.
func chooseBackend(cfg Config) string {
	if cfg.DatabaseURL != "" {
		return backendPostgres
	}
	return backendSQLite
}

// openedStore is the selected datastore plus what the job runner needs.
type openedStore struct {
	Store   contracts.Store
	Backend string
	Pool    *pgxpool.Pool // non-nil for Postgres
}

// openStore opens SQLite (default) or Postgres (when cfg.DatabaseURL is set).
// Postgres opening applies the goose and River migrations.
func openStore(ctx context.Context, cfg Config, masterKey []byte) (*openedStore, error) {
	switch chooseBackend(cfg) {
	case backendPostgres:
		pst, err := pg.Open(ctx, cfg.DatabaseURL, pg.WithRiverMigrations(), pg.WithMaxConns(pgMaxConns()))
		if err != nil {
			return nil, fmt.Errorf("postgres: %w", err)
		}
		return &openedStore{Store: pst, Backend: backendPostgres, Pool: pst.Pool()}, nil
	default:
		st, err := store.New(cfg.DataDir, masterKey)
		if err != nil {
			return nil, err
		}
		return &openedStore{Store: st, Backend: backendSQLite}, nil
	}
}

// startJobs runs River on Postgres, and the in-process queue otherwise.
func startJobs(ctx context.Context, o *openedStore, opt jobs.Options) (*jobs.Runtime, error) {
	j, _ := o.Store.(jobs.Janitor)
	if o.Pool != nil {
		return jobs.NewRiver(ctx, o.Pool, j, opt)
	}
	return jobs.NewLocal(j, opt), nil
}

// connectValkey parses url, connects and pings. It fails fast: a configured but
// unreachable Valkey would otherwise silently split replicas.
func connectValkey(ctx context.Context, url string) (valkey.Client, error) {
	opt, err := valkey.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse url: %w", err)
	}
	opt.DisableCache = true // no client-side caching is used
	c, err := valkey.NewClient(opt)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.Do(pctx, c.B().Ping().Build()).Error(); err != nil {
		c.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return c, nil
}

// newSyncHub builds the websocket hub, fanning out through Valkey when vk is
// non-nil so that several hub replicas see each other's events.
func newSyncHub(vk valkey.Client) *syncpkg.Hub {
	if vk == nil {
		return syncpkg.New()
	}
	return syncpkg.New(syncpkg.WithBus(syncpkg.NewValkeyBus(vk)))
}

// jobOptions reads optional tuning from the environment.
func jobOptions() jobs.Options {
	var o jobs.Options
	if d, err := time.ParseDuration(envcfg.Get("SYNUS_NODE_STALE_AFTER")); err == nil && d > 0 {
		o.StaleAfter = d
	}
	// The install job must outlive the installer session plus the online wait.
	o.InstallTimeout = installTimeout()
	o.JobTimeout = provision.Config{InstallTimeout: o.InstallTimeout}.JobTimeout()
	return o
}

// installTimeout is how long the SSH installer session may run
// (SYNUS_INSTALL_TIMEOUT, a Go duration; default 45m).
func installTimeout() time.Duration {
	if d, err := time.ParseDuration(envcfg.Get("SYNUS_INSTALL_TIMEOUT")); err == nil && d > 0 {
		return d
	}
	return provision.DefaultInstallTimeout
}

func logBackends(b string, hasValkey bool, jobMode string) {
	fan := "in-process"
	if hasValkey {
		fan = "valkey"
	}
	log.Printf("synus-hub: store=%s jobs=%s sync-fanout=%s", b, jobMode, fan)
}

// Postgres pool size bounds. The default suits a 100+ agent fleet (sync replay,
// River workers, LLM-usage counters) on one hub replica.
const (
	defaultPGMaxConns = 32
	minPGMaxConns     = 4
	maxPGMaxConns     = 256
)

// pgMaxConns returns the Postgres pool cap from SYNUS_PG_MAX_CONNS, clamped to
// [4, 256]. Unset or unparsable falls back to 32.
func pgMaxConns() int32 { return parsePGMaxConns(getenvTrim("SYNUS_PG_MAX_CONNS")) }

func parsePGMaxConns(v string) int32 {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		if v != "" {
			log.Printf("synus-hub: SYNUS_PG_MAX_CONNS=%q is not a number, using %d", v, defaultPGMaxConns)
		}
		return defaultPGMaxConns
	}
	if n < minPGMaxConns {
		return minPGMaxConns
	}
	if n > maxPGMaxConns {
		return maxPGMaxConns
	}
	return int32(n)
}

func getenvTrim(name string) string { return strings.TrimSpace(os.Getenv(name)) }

// fileStore picks where user files live: Postgres bytea when the hub runs on
// Postgres, else <data dir>/files (SYNUS_FILES_DIR overrides).
func fileStore(o *openedStore, cfg Config) files.Store {
	if o.Pool != nil {
		return files.NewPG(o.Pool)
	}
	return files.NewFS(envcfg.GetDefault("SYNUS_FILES_DIR", filepath.Join(cfg.DataDir, "files")))
}

// startMemoryNightly runs the nightly memory consolidation and review-log prune
// (jobs.MemoryNightly) unless SYNUS_MEMORY_CONSOLIDATE is 0/off/false/no. It does
// nothing for a store without the capabilities.
func startMemoryNightly(ctx context.Context, st any, closers *[]func()) {
	switch strings.ToLower(strings.TrimSpace(envcfg.Get("SYNUS_MEMORY_CONSOLIDATE"))) {
	case "0", "off", "false", "no":
		log.Printf("wire: nightly memory consolidation is off (SYNUS_MEMORY_CONSOLIDATE)")
		return
	}
	j := jobs.NewMemoryNightly(st, jobs.MemoryNightlyOptions{})
	if j == nil {
		return
	}
	*closers = append(*closers, j.Start(ctx))
}
