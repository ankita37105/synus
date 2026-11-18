package vaultd

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const usageText = `usage:
  synus-vaultd run [--config /etc/synus/vaultd.json]
  synus-vaultd browser-child               (started by systemd: the vault's own headless browser, see PVAULT-NODE 3.8)
  synus-vaultd migrate-env [--file PATH]   (root: import a legacy secrets/env.json, then overwrite and unlink it)
  synus-vaultd trust-reset                 (root: forget the pinned signing key so a new roster can be accepted)
  synus-vaultd trust-confirm FINGERPRINT   (root: accept the first-use signing key after comparing it with the browser)
  synus-vaultd status
  synus-vaultd fingerprint                 (this server's vault key fingerprint: compare it in Settings > Vault > Servers > Verify)
  synus-vaultd wipe                        (root: remove every record and key)
  synus-vaultd version`

// Main runs synus-vaultd (also reachable as `synus-link` invoked through the synus-vaultd
// symlink). args exclude the program name.
func Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usageText)
		return 2
	}
	switch args[0] {
	case "run":
		return runDaemon(args[1:], stderr)
	case "exec-child":
		return runExecChild(stderr) // started by synus-vault-exec@.service (socket activation) as the agent user
	case "browser-child":
		return runBrowserChild(stderr) // started by synus-vault-browser@.service (socket activation) as synus-vault-browser
	case "migrate-env":
		return cmdMigrate(args[1:], stdout, stderr)
	case "trust-reset", "wipe", "status":
		op := map[string]string{"trust-reset": "trust_reset", "wipe": "wipe", "status": "status"}[args[0]]
		var out map[string]any
		if err := DefaultClient().Do(context.Background(), op, map[string]any{}, &out); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Fprintln(stdout, string(b))
		return 0
	case "trust-confirm":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: synus-vaultd trust-confirm FINGERPRINT (shown in Settings > Private Vault and by `synus-vaultd status` as sign_pub_fp)")
			return 2
		}
		var out map[string]any
		if err := DefaultClient().Do(context.Background(), "trust_confirm", map[string]any{"fp": args[1]}, &out); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		fmt.Fprintln(stdout, "signing key confirmed")
		return 0
	case "fingerprint":
		// The Verify dialog in Settings > Vault > Servers tells the user to run this (it did not exist).
		var out map[string]any
		if err := DefaultClient().Do(context.Background(), "status", map[string]any{}, &out); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		fp, _ := out["vault_pub_fp"].(string)
		if fp == "" {
			fmt.Fprintln(stderr, "error: the vault daemon did not report a key fingerprint")
			return 1
		}
		fmt.Fprintln(stdout, fp)
		return 0
	case "version", "--version":
		fmt.Fprintln(stdout, "synus-vaultd", Version)
		return 0
	}
	fmt.Fprintln(stderr, usageText)
	return 2
}

func cmdMigrate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate-env", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "/home/synus/.synus/secrets/env.json", "legacy env.json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	n, err := MigrateEnvFile(context.Background(), DefaultClient(), *file)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintf(stdout, "imported %d legacy credential(s)\n", n)
	return 0
}

func runDaemon(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", ConfigPath(), "config file")
	debug := fs.Bool("debug", false, "debug logging")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: lvl}))
	cfg, err := LoadConfig(*cfgPath)
	if err != nil {
		log.Error("config", "error", err)
		return 1
	}
	d, err := New(cfg)
	if err != nil {
		log.Error("open store", "error", err)
		return 1
	}
	if cfg.EnvJSON != "" {
		if n, err := d.MigrateEnvJSON(cfg.EnvJSON); err != nil {
			log.Warn("env.json migration skipped", "error", err)
		} else if n > 0 {
			log.Info("migrated legacy credentials", "count", n)
		}
	}
	srv := &Server{D: d, Path: cfg.Socket, Group: cfg.SocketGroup, Log: log}
	if err := srv.Listen(); err != nil {
		log.Error("listen", "error", err)
		return 1
	}
	defer os.Remove(cfg.Socket)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.Done:
				stop()
				return
			case <-t.C:
				d.S.mu.Lock()
				d.S.sweepPending()
				d.S.mu.Unlock()
			}
		}
	}()
	log.Info("synus-vaultd listening", "socket", cfg.Socket, "fp", d.vaultFP(), "version", Version)
	if err := srv.Serve(ctx); err != nil {
		log.Error("serve", "error", err)
		return 1
	}
	return 0
}
