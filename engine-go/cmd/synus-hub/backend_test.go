package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/synus/hub/internal/jobs"
	"github.com/synus/hub/internal/provision"
)

func clearDBEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"SYNUS_DATABASE_URL", "NX_DATABASE_URL", "DATABASE_URL",
		"SYNUS_VALKEY_URL", "NX_VALKEY_URL", "VALKEY_URL"} {
		t.Setenv(k, "")
	}
}

func TestBackendSelection(t *testing.T) {
	cases := []struct {
		name       string
		env        map[string]string
		wantURL    string
		wantKind   string
		wantValkey string
	}{
		{"nothing set -> sqlite", nil, "", backendSQLite, ""},
		{"DATABASE_URL", map[string]string{"DATABASE_URL": "postgres://a/b"}, "postgres://a/b", backendPostgres, ""},
		{"SYNUS_DATABASE_URL", map[string]string{"SYNUS_DATABASE_URL": "postgres://s/b"}, "postgres://s/b", backendPostgres, ""},
		{"SYNUS wins over DATABASE_URL", map[string]string{"SYNUS_DATABASE_URL": "postgres://s/b", "DATABASE_URL": "postgres://a/b"}, "postgres://s/b", backendPostgres, ""},
		{"whitespace only -> sqlite", map[string]string{"DATABASE_URL": "   "}, "", backendSQLite, ""},
		{"valkey generic", map[string]string{"VALKEY_URL": "valkey://v:6379"}, "", backendSQLite, "valkey://v:6379"},
		{"valkey SYNUS wins", map[string]string{"VALKEY_URL": "valkey://a", "SYNUS_VALKEY_URL": "valkey://b"}, "", backendSQLite, "valkey://b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clearDBEnv(t)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			cfg := loadConfig()
			if cfg.DatabaseURL != c.wantURL || cfg.ValkeyURL != c.wantValkey {
				t.Fatalf("cfg db=%q valkey=%q, want %q / %q", cfg.DatabaseURL, cfg.ValkeyURL, c.wantURL, c.wantValkey)
			}
			if got := chooseBackend(cfg); got != c.wantKind {
				t.Fatalf("backend = %s, want %s", got, c.wantKind)
			}
		})
	}
}

func TestOpenStoreSQLiteDefault(t *testing.T) {
	o, err := openStore(context.Background(), Config{DataDir: t.TempDir()}, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer o.Store.(interface{ Close() error }).Close()
	if o.Backend != backendSQLite || o.Pool != nil {
		t.Fatalf("got %+v", o)
	}
	if _, ok := o.Store.(jobs.Janitor); !ok {
		t.Fatal("sqlite store must satisfy jobs.Janitor")
	}
}

func TestOpenStorePostgresBadURL(t *testing.T) {
	_, err := openStore(context.Background(), Config{DatabaseURL: "postgres://%zz", DataDir: t.TempDir()}, make([]byte, 32))
	if err == nil || !strings.Contains(err.Error(), "postgres") {
		t.Fatalf("want a postgres error, got %v", err)
	}
}

func TestStartJobsFallsBackToLocalQueue(t *testing.T) {
	o, err := openStore(context.Background(), Config{DataDir: t.TempDir()}, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer o.Store.(interface{ Close() error }).Close()
	rt, err := startJobs(context.Background(), o, jobOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if rt.Mode != "local" {
		t.Fatalf("mode = %s, want local", rt.Mode)
	}
	if _, ok := rt.Queue.(*provision.GoQueue); !ok {
		t.Fatalf("queue = %T", rt.Queue)
	}
}

func TestJobOptionsStaleAfter(t *testing.T) {
	t.Setenv("SYNUS_NODE_STALE_AFTER", "90s")
	if got := jobOptions().StaleAfter; got != 90*time.Second {
		t.Fatalf("StaleAfter = %v", got)
	}
	t.Setenv("SYNUS_NODE_STALE_AFTER", "garbage")
	if got := jobOptions().StaleAfter; got != 0 {
		t.Fatalf("invalid value must fall back to the default, got %v", got)
	}
}

func TestConnectValkeyAndSyncHub(t *testing.T) {
	if h := newSyncHub(nil); h == nil {
		t.Fatal("nil hub")
	}
	mr := miniredis.RunT(t)
	// miniredis only speaks RESP2; connectValkey tries RESP3 first and falls back.
	c, err := connectValkey(context.Background(), "redis://"+mr.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	h := newSyncHub(c)
	h.Close()

	if _, err := connectValkey(context.Background(), "http://nope"); err == nil {
		t.Fatal("bad scheme must fail")
	}
	addr := mr.Addr()
	mr.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := connectValkey(ctx, "redis://"+addr); err == nil {
		t.Fatal("unreachable valkey must fail startup")
	}
}
