// nx-hub is the single Nexus backend binary: HTTP API + WebSocket sync hub +
// metered LLM gateway + sub-agent supervisor, backed by SQLite. Designed to run
// as one container on a modest VPS.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Config is loaded from the environment. Keep it tiny.
type Config struct {
	Addr      string // e.g. ":8642"
	DataDir   string // where control.db and vaults/ live
	MasterKey string // base64 32-byte key for sealing api_keys
}

func loadConfig() Config {
	c := Config{
		Addr:      env("NX_ADDR", ":8642"),
		DataDir:   env("NX_DATA_DIR", "/data"),
		MasterKey: os.Getenv("NX_MASTER_KEY"),
	}
	return c
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	cfg := loadConfig()
	log.Printf("nx-hub starting on %s (data=%s)", cfg.Addr, cfg.DataDir)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Modules are wired here once each internal package lands (store, embed,
	// gateway, subagent, sync, httpapi). See docs/ARCHITECTURE.md and
	// internal/contracts for the boundaries. buildRouter assembles them.
	router, cleanup, err := buildRouter(ctx, cfg)
	if err != nil {
		log.Fatalf("wiring failed: %v", err)
	}
	defer cleanup()

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
}
