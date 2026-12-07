package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/embed"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/httpapi"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/mailer"
	"github.com/synus/hub/internal/provision"
	"github.com/valkey-io/valkey-go"
)

// buildRouter assembles every synus-hub module into a single http.Handler and
// a cleanup function, following the seams declared in internal/contracts. The
// wiring order mirrors the dependency graph:
//
//	store   <- SQLite (control.db + per-user vaults) or Postgres when DATABASE_URL is set
//	embed   <- local ONNX / hash embedder (no external API)
//	sync    <- websocket fan-out hub, replaying from store
//	httpapi <- REST API + ws upgrade + embedded web app
//
// It is deliberately allocation-light: one of each module, no background
// workers beyond what each module starts for itself, so the whole thing fits a
// 2 vCPU / 4 GB VPS.
func buildRouter(ctx context.Context, cfg Config) (http.Handler, func(), error) {

	// ---- store ----
	tokSecret, err := resolveTokenSecret(envcfg.Get("SYNUS_TOKEN_SECRET"))
	if err != nil {
		return nil, nil, err
	}
	masterKey, err := resolveMasterKey(cfg.MasterKey, tokSecret)
	if err != nil {
		return nil, nil, err
	}
	// The hub process keeps no master key for its own needs: the store and the
	// account-security sealing get a key derived from the signing secret; blob
	// crypto for connectors and cloud model keys lives in synus-keyd.
	localKey := deriveLocalKey(tokSecret)
	opened, err := openStore(ctx, cfg, localKey)
	if err != nil {
		return nil, nil, fmt.Errorf("wire: store: %w", err)
	}
	st := opened.Store

	// cleanup is accumulated as we build so an error midway still releases the
	// resources opened so far.
	var closers []func()
	cleanup := func() {
		// Close in reverse construction order.
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	closers = append(closers, func() {
		if cerr := st.Close(); cerr != nil {
			log.Printf("wire: store close: %v", cerr)
		}
	})

	// ---- valkey (optional) ----
	var vk valkey.Client
	if cfg.ValkeyURL != "" {
		vk, err = connectValkey(ctx, cfg.ValkeyURL)
		if err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("wire: valkey: %w", err)
		}
		closers = append(closers, vk.Close)
	}

	// ---- embedder ----
	// SYNUS_MODEL_PATH points at an all-MiniLM-L6-v2 ONNX file (with vocab.txt
	// alongside). When unset or missing, embed.New returns the deterministic,
	// dependency-free hash embedder so the box boots with zero model download.
	emb, err := embed.New(envcfg.Get("SYNUS_MODEL_PATH"))
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("wire: embedder: %w", err)
	}
	// The ONNX backend owns a native session; release it if it exposes Close.
	if c, ok := emb.(interface{ Close() error }); ok {
		closers = append(closers, func() {
			if cerr := c.Close(); cerr != nil {
				log.Printf("wire: embedder close: %v", cerr)
			}
		})
	}

	// ---- sync hub ----
	hub := newSyncHub(vk)
	closers = append(closers, hub.Close)

	// ---- node link + provisioning ----
	if cfg.PublicURL != "" && !httpapi.ValidPublicURL(cfg.PublicURL) {
		cleanup()
		return nil, nil, fmt.Errorf("wire: SYNUS_PUBLIC_URL %q must look like https://hub.example.com (scheme, host, optional port/path; no query or spaces)", cfg.PublicURL)
	}
	if cfg.AllowPrivateHosts {
		log.Printf("wire: WARNING SYNUS_ALLOW_PRIVATE_HOSTS=1 disables the SSRF deny-list for SSH provisioning (dev only)")
	}
	// A restart drops every websocket, so reset node status - but only when this
	// is the sole replica. With Valkey (multiple replicas) the periodic stale-node
	// sweep corrects status instead, so a restart does not flap other replicas' nodes.
	if vk == nil {
		if err := st.MarkAllNodesOffline(ctx); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("wire: reset node status: %w", err)
		}
	}

	// The sweeper starts inside startJobs, before the link hub exists: bind it late.
	var linkRef atomic.Pointer[linkhub.Hub]
	jopt := jobOptions()
	jopt.OnStaleInstalls = func(ctx context.Context, nodes []contracts.Node) {
		if l := linkRef.Load(); l != nil {
			for _, n := range nodes {
				l.EmitNodeStatus(ctx, n.UserID, n.ID, "", n.InstallError)
			}
		}
	}
	runtime, err := startJobs(ctx, opened, jopt)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("wire: jobs: %w", err)
	}
	closers = append(closers, runtime.Close)
	startMemoryNightly(ctx, st, &closers)
	logBackends(opened.Backend, vk != nil, runtime.Mode)
	// Per-node connector tokens: issued by the link hub on every node
	// (re)connect, verified by /api/mcp. Only when connectors and a public URL exist.
	tokens := connectortools.NewTokens()
	_, connectorsOn := st.(connectors.Store)
	linkOpts := linkhub.Options{Publish: hub.Publish}
	if connectorsOn && cfg.PublicURL != "" {
		linkOpts.IssueMCPToken = tokens.IssueNodeToken
		linkOpts.RevokeMCPToken = tokens.Revoke
		linkOpts.MCPURL = strings.TrimRight(cfg.PublicURL, "/") + "/api/mcp"
	}
	link := linkhub.New(st, linkOpts)
	linkRef.Store(link)
	closers = append(closers, link.Close)
	var prov *provision.Provisioner
	if cfg.PublicURL != "" {
		prov = httpapi.NewProvisioner(st, link,
			provision.Config{AllowPrivate: cfg.AllowPrivateHosts, PublicURL: cfg.PublicURL, InstallTimeout: installTimeout()},
			cfg.InstallScript, cfg.BundleDir, runtime.Queue)
		closers = append(closers, prov.Close)
	} else {
		log.Printf("wire: SYNUS_PUBLIC_URL is not set: adding servers (SSH or join token) and /install.sh are disabled")
	}

	// ---- http api ----
	// The hub is passed as both the websocket server (WS) and the live
	// publisher (Publish), so a freshly appended event fans out to connected
	// clients immediately while still being replayable from the vault log.
	kd := startKeyd(ctx, cfg)
	closers = append(closers, kd.Close)
	hubKeys, err := kd.HubKeys(st, masterKey)
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("wire: hub keys: %w", err)
	}
	// Connectors (Gmail/Calendar/Drive/GitHub/MCP): needs a store with the
	// connector tables (SQLite and Postgres both have them).
	var connMgr *connectors.Manager
	if cs, ok := st.(connectors.Store); ok {
		connMgr, err = kd.Connectors(cs, masterKey, connectors.Config{
			PublicURL:          cfg.PublicURL,
			GoogleClientID:     envcfg.Get("SYNUS_GOOGLE_CLIENT_ID"),
			GoogleClientSecret: envcfg.Get("SYNUS_GOOGLE_CLIENT_SECRET"),
			GitHubClientID:     envcfg.Get("SYNUS_GITHUB_CLIENT_ID"),
			GitHubClientSecret: envcfg.Get("SYNUS_GITHUB_CLIENT_SECRET"),
			AllowPrivate:       cfg.AllowPrivateHosts,
			CatalogPath:        envcfg.Get("SYNUS_CATALOG_PATH"),
		})
		if err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("wire: connectors: %w", err)
		}
	}
	// The Private Vault "hub" key wrap (every signed-in browser opens the vault)
	// is sealed under this key, so the hub keeps a copy for that one purpose.
	pvaultMaster := append([]byte(nil), masterKey...)
	// Everything that needed the master key is built: wipe it from this process.
	kd.Handoff(masterKey)
	var connSvc connectors.Service // stays a nil interface when connectors are off
	if connMgr != nil {
		connSvc = connMgr
	}
	// Optional SMTP (SYNUS_SMTP_URL) for verification codes and vault alerts.
	mail, err := mailer.FromEnv()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if !mail.Enabled() {
		log.Printf("wire: SYNUS_SMTP_URL is not set: email codes and vault alerts are disabled")
	}
	handler := httpapi.New(httpapi.Deps{
		Store:       st,
		Embedder:    emb,
		WS:          hub,
		TokenSecret: tokSecret,
		Publish:     hub.Publish,

		Link:              link,
		Prov:              prov,
		PublicURL:         cfg.PublicURL,
		BundleDir:         cfg.BundleDir,
		InstallScriptPath: cfg.InstallScript,
		NewLimiter:        valkeyLimiters(vk),
		HubKeys:           hubKeys,
		ConnectorManager:  connMgr,
		Connectors:        connSvc,
		NodeTokens:        tokens,
		Files:             fileStore(opened, cfg),
		HubKey:            localKey,
		PVaultMasterKey:   pvaultMaster,
		Keyd:              kd,
		Mailer:            mail,
	})

	return handler, cleanup, nil
}

// minSecretBytes is the minimum decoded length for SYNUS_MASTER_KEY and
// SYNUS_TOKEN_SECRET. Anything shorter is brute-forceable / below the AES-256
// and HMAC-SHA256 key size, so the process refuses to start.
const minSecretBytes = 32

// decodeSecret turns a configured secret into raw bytes. A standard or raw
// base64 value is decoded; any other string is used verbatim as key material.
func decodeSecret(configured string) []byte {
	if raw, err := base64.StdEncoding.DecodeString(configured); err == nil && len(raw) > 0 {
		return raw
	}
	if raw, err := base64.RawStdEncoding.DecodeString(configured); err == nil && len(raw) > 0 {
		return raw
	}
	return []byte(configured)
}

// resolveMasterKey turns the configured master key into raw bytes for the
// store's AES-GCM sealing of hub-owned secrets. A standard or raw base64 value
// is decoded; any other string is used as key material verbatim. When unset it
// is derived from the (already validated) token secret so a minimal deploy
// needs only SYNUS_TOKEN_SECRET. A short explicit key is fatal.
func resolveMasterKey(configured string, tokenSecret []byte) ([]byte, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		if len(tokenSecret) < minSecretBytes {
			return nil, fmt.Errorf("wire: SYNUS_MASTER_KEY is required when no valid SYNUS_TOKEN_SECRET is available")
		}
		m := hmac.New(sha256.New, tokenSecret)
		m.Write([]byte("synus-hub/master-key/v1"))
		return m.Sum(nil), nil
	}
	raw := decodeSecret(configured)
	if len(raw) < minSecretBytes {
		return nil, fmt.Errorf("wire: SYNUS_MASTER_KEY must decode to at least %d bytes (got %d); generate one with: openssl rand -base64 32", minSecretBytes, len(raw))
	}
	return raw, nil
}

// resolveTokenSecret validates the secret used to sign session tokens. It is
// required and must decode (base64, or verbatim) to at least 32 bytes; a
// missing or weak secret would let tokens be forged or reset on every restart.
func resolveTokenSecret(configured string) ([]byte, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return nil, fmt.Errorf("wire: SYNUS_TOKEN_SECRET is required (base64 secret, at least %d bytes, used to sign session tokens); generate one with: openssl rand -base64 32", minSecretBytes)
	}
	raw := decodeSecret(configured)
	if len(raw) < minSecretBytes {
		return nil, fmt.Errorf("wire: SYNUS_TOKEN_SECRET must decode to at least %d bytes (got %d); generate one with: openssl rand -base64 32", minSecretBytes, len(raw))
	}
	return raw, nil
}
