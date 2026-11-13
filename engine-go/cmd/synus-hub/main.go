// synus-hub is the Synus control plane: HTTP API + WebSocket sync hub, backed by
// SQLite. It never calls an LLM itself; agents run on the users own VPS (see
// docs/SYNUS-API.md). Designed to run as one container on a modest VPS.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/synus/hub/internal/envcfg"
)

// Config is loaded from the environment. Keep it tiny.
type Config struct {
	DatabaseURL string // SYNUS_DATABASE_URL / DATABASE_URL: Postgres; empty = SQLite in DataDir
	ValkeyURL   string // SYNUS_VALKEY_URL / VALKEY_URL: cross-replica sync fan-out; empty = in-process

	Addr      string // e.g. ":8642"
	DataDir   string // where control.db and vaults/ live
	MasterKey string // base64 key for sealing hub-owned secrets; optional, derived from SYNUS_TOKEN_SECRET if unset

	PublicURL         string // SYNUS_PUBLIC_URL: external hub URL (required to add servers)
	BundleDir         string // SYNUS_BUNDLE_DIR: manifest.json + agent tarballs
	InstallScript     string // SYNUS_INSTALL_SCRIPT: node bootstrap script path
	AllowPrivateHosts bool   // SYNUS_ALLOW_PRIVATE_HOSTS=1: dev only, disables the SSRF deny-list
}

func loadConfig() Config {
	c := Config{
		DatabaseURL: databaseURL(),
		ValkeyURL:   valkeyURL(),

		Addr:      envcfg.GetDefault("SYNUS_ADDR", ":8642"),
		DataDir:   envcfg.GetDefault("SYNUS_DATA_DIR", "/data"),
		MasterKey: envcfg.Get("SYNUS_MASTER_KEY"),

		PublicURL:         publicURL(),
		BundleDir:         envcfg.Get("SYNUS_BUNDLE_DIR"),
		InstallScript:     envcfg.Get("SYNUS_INSTALL_SCRIPT"),
		AllowPrivateHosts: envcfg.Get("SYNUS_ALLOW_PRIVATE_HOSTS") == "1",
	}
	return c
}

func main() {
	if len(os.Args) > 1 { // sidecar subcommands (docs/specs/KEYD.md)
		switch os.Args[1] {
		case "keyd":
			os.Exit(runKeyd())
		case "keyd-supervisor":
			os.Exit(runSupervisor())
		}
	}
	cfg := loadConfig()
	rootPhase(cfg)     // uid split + privilege drop when started as root (Linux)
	cfg = loadConfig() // re-read: the re-exec may have removed SYNUS_MASTER_KEY from the environment
	log.Printf("synus-hub starting on %s (data=%s)", cfg.Addr, cfg.DataDir)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Modules (store, embed, sync, httpapi) are wired in wire.go. See docs/ARCHITECTURE.md and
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

// publicURL returns SYNUS_PUBLIC_URL, or else the URL Coolify injects for the
// app (COOLIFY_URL, then COOLIFY_FQDN; comma-separated when several domains are
// set — the first one wins), so a Coolify deploy needs no extra variable.
func publicURL() string {
	for _, name := range []string{"SYNUS_PUBLIC_URL", "COOLIFY_URL", "COOLIFY_FQDN"} {
		v := strings.TrimSpace(envcfg.Get(name))
		if name != "SYNUS_PUBLIC_URL" {
			v = strings.TrimSpace(strings.Split(v, ",")[0])
			if v != "" && !strings.Contains(v, "://") {
				v = "https://" + v
			}
		}
		if v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return ""
}
