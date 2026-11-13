package main

// keyd_cmd.go: the `synus-hub keyd` sidecar entry point (docs/specs/KEYD.md).
// It holds the master key, the per-user data keys and the OAuth refresh
// tokens; the web-facing hub process talks to it over a unix socket.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/httpapi"
	"github.com/synus/hub/internal/keyd"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/store/pg"
)

// Environment set by the hub for its keyd child (all optional for operators).
const (
	envKeydSocket = "SYNUS_KEYD_SOCKET"      // unix socket path
	envKeydAddr   = "SYNUS_KEYD_ADDR"        // host:port, tcp+token fallback (no peer credentials)
	envKeydToken  = "SYNUS_KEYD_TOKEN"       // shared token for the tcp fallback
	envKeydIso    = "SYNUS_KEYD_ISOLATION"   // uid_split | same_uid
	envKeydPeer   = "SYNUS_KEYD_PEER_UID"    // comma list of uids allowed to connect
	envKeydShared = "SYNUS_KEYD_SHARED"      // 1: several hub replicas share the database
	envKeydSplit  = "SYNUS_KEYD_SPLIT"       // 1: a root supervisor runs keyd as its own uid
	envKeydOff    = "SYNUS_KEYD"             // off: skip keyd (legacy in-process keys)
	envKeydWatch  = "SYNUS_KEYD_WATCH_STDIN" // 1: exit when stdin closes (parent died)
)

// Fixed uids of the split layout (see the Dockerfile).
const (
	hubUID   = 10001
	hubGID   = 10001
	keydUID  = 10002
	keydGID  = 10002
	keydSock = "keyd/keyd.sock" // relative to the data dir
)

// runKeyd is the `synus-hub keyd` subcommand. It returns the exit code.
func runKeyd() int {
	hardenProcess()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if os.Getenv(envKeydWatch) == "1" {
		// Our parent holds the write end of our stdin: when it dies (also on
		// platforms without Pdeathsig) the read hits EOF and we exit.
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			log.Printf("parent process is gone, exiting")
			stop()
		}()
	}
	dataDir := envcfg.GetDefault("SYNUS_DATA_DIR", "/data")
	menv := keyd.MasterEnv{
		MasterKey:   envcfg.Get("SYNUS_MASTER_KEY"),
		TokenSecret: envcfg.Get("SYNUS_TOKEN_SECRET"),
		Shared:      os.Getenv(envKeydShared) == "1",
	}
	dbURL := databaseURL()
	// Key material and database credentials are read once; nothing else in this
	// process needs them in its environment.
	for _, n := range []string{"SYNUS_MASTER_KEY", "NX_MASTER_KEY", "SYNUS_TOKEN_SECRET", "NX_TOKEN_SECRET"} {
		_ = os.Unsetenv(n)
	}
	master, err := keyd.ResolveMaster(dataDir, menv)
	if err != nil {
		log.Printf("fatal: %v", err)
		return 1
	}
	lockMemory(master.IKM)
	log.Printf("key material: %s", master.Mode)

	db, closeDB, err := openKeydDB(ctx, dataDir, dbURL)
	if err != nil {
		log.Printf("fatal: database: %v", err)
		return 1
	}
	defer closeDB()

	iso := os.Getenv(envKeydIso)
	if iso == "" {
		iso = "same_uid"
	}
	srv, err := keyd.NewServer(keyd.Options{Master: master, DB: db, Isolation: iso, Version: httpapi.Version})
	if err != nil {
		log.Printf("fatal: %v", err)
		return 1
	}
	defer srv.Close()
	cust, err := connectors.NewCustodian(keyd.NarrowStore(db), srv.Sealer(), connectors.Config{
		PublicURL:          publicURL(),
		GoogleClientID:     envcfg.Get("SYNUS_GOOGLE_CLIENT_ID"),
		GoogleClientSecret: envcfg.Get("SYNUS_GOOGLE_CLIENT_SECRET"),
		GitHubClientID:     envcfg.Get("SYNUS_GITHUB_CLIENT_ID"),
		GitHubClientSecret: envcfg.Get("SYNUS_GITHUB_CLIENT_SECRET"),
		AllowPrivate:       envcfg.Get("SYNUS_ALLOW_PRIVATE_HOSTS") == "1",
	})
	if err != nil {
		log.Printf("fatal: custodian: %v", err)
		return 1
	}
	srv.SetCustodian(cust)
	srv.StartBackground(ctx)

	ln, auth, err := keydListener(iso)
	if err != nil {
		log.Printf("fatal: listen: %v", err)
		return 1
	}
	log.Printf("ready (isolation=%s)", iso)
	if err := srv.Serve(ctx, ln, auth); err != nil {
		log.Printf("serve: %v", err)
		return 1
	}
	return 0
}

// openKeydDB opens the narrow database handle: Postgres when configured, else
// the SQLite control.db (which may not exist yet while the hub is creating it).
func openKeydDB(ctx context.Context, dataDir, dbURL string) (keyd.DB, func(), error) {
	var lastErr error
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if dbURL != "" {
			st, err := pg.OpenKeyd(ctx, dbURL)
			if err == nil {
				return st, func() { _ = st.Close() }, nil
			}
			lastErr = err
		} else {
			st, err := store.OpenKeyd(dataDir)
			if err == nil {
				return st, func() { _ = st.CloseKeyd() }, nil
			}
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, nil, lastErr
}

// keydListener builds the listener and connection authentication.
func keydListener(iso string) (net.Listener, keyd.ConnAuth, error) {
	if sock := os.Getenv(envKeydSocket); sock != "" {
		mode := os.FileMode(0o600)
		uids := []uint32{uint32(os.Getuid())}
		if iso == "uid_split" {
			mode = 0o660
			uids = nil
		}
		for _, f := range strings.Split(os.Getenv(envKeydPeer), ",") {
			if n, err := strconv.ParseUint(strings.TrimSpace(f), 10, 32); err == nil {
				uids = append(uids, uint32(n))
			}
		}
		ln, err := keyd.ListenUnix(sock, mode)
		if err != nil {
			return nil, keyd.ConnAuth{}, err
		}
		if iso == "uid_split" {
			// keyd is a member of the hub's group: let the hub's group connect.
			if err := os.Chown(sock, -1, hubGID); err != nil {
				_ = ln.Close()
				return nil, keyd.ConnAuth{}, fmt.Errorf("chown socket: %w", err)
			}
		}
		return ln, keyd.ConnAuth{CheckPeer: keyd.PeerUIDCheck(uids...)}, nil
	}
	addr, token := os.Getenv(envKeydAddr), os.Getenv(envKeydToken)
	if addr == "" || token == "" {
		return nil, keyd.ConnAuth{}, errors.New("neither SYNUS_KEYD_SOCKET nor SYNUS_KEYD_ADDR+SYNUS_KEYD_TOKEN is set")
	}
	_ = os.Unsetenv(envKeydToken)
	ln, err := net.Listen("tcp", addr)
	return ln, keyd.ConnAuth{Token: token}, err
}

// keydSocketPath is where the hub and keyd meet inside the data dir.
func keydSocketPath(dataDir string) string {
	return filepath.Join(dataDir, filepath.FromSlash(keydSock))
}
