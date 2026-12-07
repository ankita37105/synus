package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/httpapi/accountstore"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/mailer"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/skills"
	"github.com/synus/hub/internal/templates"
	"github.com/synus/hub/internal/updates"
	"github.com/synus/hub/internal/wire"
)

// WSServer is the sync websocket seam. It is declared locally (rather than
// importing the sync package) so httpapi can be built and tested on its own;
// the sync hub satisfies this at wiring time.
type WSServer interface {
	ServeWS(w http.ResponseWriter, r *http.Request, userID string, store contracts.EventStore) error
}

// Deps are the collaborators the HTTP layer needs. All are interfaces so the
// package stays decoupled from concrete implementations.
type Deps struct {
	Store contracts.Store
	// Embedder is kept for the RAG helpers (rag.go); the hub no longer calls
	// LLMs itself.
	Embedder contracts.Embedder
	WS       WSServer

	// TokenSecret signs session tokens. Optional: a random per-process secret
	// is used when empty (tokens then reset on restart).
	TokenSecret []byte

	// Publish optionally fans a freshly appended event out to live websocket
	// clients of userID. Nil-safe: when unset, clients still receive events by
	// replaying the persisted log via GET /api/events / the WS hub.
	Publish func(userID string, e contracts.SyncEvent)

	// Link is the node link hub (connected-node registry + event ingestion).
	// Nil disables the node/chat routes (they answer 503).
	Link *linkhub.Hub
	// Prov runs SSH provisioning. Nil disables POST /api/nodes and confirm-host.
	Prov *provision.Provisioner
	// PublicURL is the externally reachable hub base URL (SYNUS_PUBLIC_URL). It is
	// templated into install.sh and the join-token command; required for
	// provisioning and manual installs.
	PublicURL string
	// BundleDir holds manifest.json plus agent tarballs (SYNUS_BUNDLE_DIR).
	BundleDir string
	// InstallScriptPath is the node bootstrap script (SYNUS_INSTALL_SCRIPT).
	InstallScriptPath string

	// Accounts backs server-side sessions, account management and the admin
	// console. When nil, Store is used if it implements accountstore.Store
	// (the SQLite store does). With neither, tokens fall back to stateless
	// HMAC tokens and the session/account/admin routes answer 503.
	Accounts accountstore.Store
	// AdminEmails grants admin to these emails in addition to the bootstrap
	// admin (the first registered user). When nil it is read from
	// SYNUS_ADMIN_EMAILS (comma/space separated).
	AdminEmails []string
	// NewLimiter optionally supplies rate limiters (name is a stable id such
	// as "login"). Nil = in-process fixed-window limiters.
	// cmd/synus-hub supplies Valkey-backed limiters when VALKEY_URL is set.
	NewLimiter func(name string, limit int, window time.Duration) Limiter

	// HubKeys encrypts/decrypts hub-stored model keys (secret storage "hub") and
	// resolves them to model clients. Nil: hub storage answers 503.
	HubKeys hubkeys.Service

	// Files stores uploaded and agent-created files (/api/files, cloud mode).
	// Nil: the files routes answer 503 and cloud runs cannot create files.
	Files files.Store
	// CloudTools overrides the built-in agent's toolbox (tests). Nil = tools.NewSet.
	CloudTools cloudagent.Toolbox

	// Connectors backs the connector tools and the hub MCP endpoint (POST
	// /api/mcp). Nil: /api/mcp answers 503.
	Connectors connectors.Service
	// TemplateRoutines lets template export/install read and create a bot's
	// routines (Phase 2). Nil: templates carry no routines on export and the
	// suggested routines are only recorded on install.
	TemplateRoutines templates.Routines

	// ConnectorManager runs the /api/connectors routes (accounts, OAuth, catalog).
	// Nil: they answer 503. When unset and Connectors is a *connectors.Manager, that is used.
	ConnectorManager *connectors.Manager
	// NodeTokens is the registry of per-node bearer tokens for /api/mcp. Create
	// it with connectortools.NewTokens, share it with the link hub (which calls
	// IssueNodeToken on node connect). Nil: a private registry nobody can issue
	// into (every call is then 401).
	NodeTokens *connectortools.Tokens
	// ConnectorToolOpts overrides provider endpoints/clients (tests).
	ConnectorToolOpts connectortools.Options

	// HubKey seals account-security secrets at rest (the TOTP secret) and keys the
	// HMACs of OTP and backup-code hashes. cmd/synus-hub passes the master key.
	// Optional: derived from TokenSecret when empty.
	HubKey []byte
	// PVaultMasterKey is the master key (SYNUS_MASTER_KEY) the "hub" Private Vault
	// key wrap is derived from (docs/specs/PVAULT-API.md "Hub wrap"). Empty: the
	// /api/pvault/hub-wrap routes answer 503 and the browser falls back to the
	// per-browser unlock flow. cmd/synus-hub copies it before keyd takes the key.
	PVaultMasterKey []byte
	// Keyd is the key custodian (synus-keyd): isolation report, private-connector
	// leases and the "used by" log. Nil: those routes answer 503 keyd_unavailable.
	Keyd KeydService
	// Mailer sends verification codes and vault alerts (SYNUS_SMTP_URL). Nil: email
	// features answer 503 mailer_unavailable and the vault uses factor-free step-up.
	Mailer mailer.Mailer
}

// server carries resolved dependencies for the handlers.
type server struct {
	settings *userSettings // per-user settings (settings.go)
	deps     Deps
	signer   *tokenSigner

	// postFinish counts model calls made after a task finished (llm_scope.go grace window).
	postFinish postFinishCalls

	// loginLimiter throttles POST /api/login per client IP and per account to
	// slow credential brute force.
	// It also guards password re-entry (password change, account deletion).
	loginLimiter Limiter

	// nodeCreateLimiter throttles POST /api/nodes and /api/nodes/join-token;
	// registerLimiter throttles POST /api/node/register per client IP.
	nodeCreateLimiter Limiter
	registerLimiter   Limiter
	bundleLimiter     Limiter
	secretTestLimiter Limiter

	releases updates.Source
	// updates rolls releases out to connected nodes. Non-nil whenever Deps.Link is set.
	updates *updates.Scheduler

	// acct is the session/account/admin store (nil = stateless tokens).
	acct        accountstore.Store
	adminEmails map[string]bool

	// orch runs server selection, the project lock/queue, memory context and
	// delegation. Non-nil whenever Deps.Link is set.
	orch *orch.Orch

	// spaCSP is the Content-Security-Policy for the web app, including the
	// sha256 of every inline script in the embedded index.html.
	spaCSP string

	// cloud is the hub's built-in agent (nil unless Deps.HubKeys and Deps.Link are set).
	cloud *cloudagent.Agent
	// skills is the skill library index the cloud agent uses (nil: none).
	skills *skills.Index

	// mcp is the hub MCP endpoint state (see mcp.go).
	mcp *mcpState

	// tplLimiter rate-limits the public template reads (templates.go).
	tplLimiter Limiter
}

// Version is the hub build version reported by GET /api/health. Override at
// link time: -ldflags "-X github.com/synus/hub/internal/httpapi.Version=1.2.3".
var Version = "dev"

// Commit (full git SHA) and BuildTime (UTC RFC 3339) are set at link time like
// Version and reported by GET /api/version. Either may be empty.
var Commit, BuildTime string

// SessionCookie is the name of the HttpOnly session cookie.
const SessionCookie = "synus_session"

// New builds the HTTP handler for synus-hub: REST API, auth, the sync
// websocket upgrade, and (optionally) the embedded web app at /. The API
// surface is specified in docs/SYNUS-API.md.
func New(deps Deps) http.Handler {
	mk := func(name string, limit int, window time.Duration) Limiter {
		if deps.NewLimiter != nil {
			if l := deps.NewLimiter(name, limit, window); l != nil {
				return l
			}
		}
		return newRateLimiter(limit, window, loginMaxKeys)
	}
	s := &server{
		settings:     newUserSettings(deps.Store),
		deps:         deps,
		signer:       newTokenSigner(deps.TokenSecret),
		loginLimiter: mk("login", loginMaxAttempts, loginWindow),

		nodeCreateLimiter: mk("node_create", nodeCreateMax, nodeCreateWindow),
		registerLimiter:   mk("node_register", registerMax, registerWindow),
		bundleLimiter:     mk("node_bundle", bundleMax, registerWindow),
		secretTestLimiter: mk("secret_test", secretTestMax, time.Minute),
	}
	s.acct = deps.Accounts
	if s.acct == nil {
		if a, ok := deps.Store.(accountstore.Store); ok {
			s.acct = a
		}
	}
	if s.acct != nil {
		s.acct = newCachedAccounts(s.acct) // 10 s session cache; see sessioncache.go
	}
	if s.acct == nil {
		log.Printf("httpapi: no account store; using stateless session tokens (no revocation, no admin console)")
	}
	s.adminEmails = parseAdminEmails(deps.AdminEmails)
	if deps.Link != nil {
		s.orch = orch.New(deps.Store, deps.Link, deps.Embedder)
		deps.Link.SetHandler(s.orch) // the link hub closes it with itself
		s.updates = updates.New(updates.Config{
			Link: deps.Link, Store: deps.Store, Release: s.loadRelease,
			Timeout: updates.DefaultTimeout, // >= the node's agent update budget (scheduler.go)
		})
		busy := newNodeBusy(s)
		s.updates.SetBusy(busy)
		s.updates.SetAutoUpdate(s.settings)
		if s.deps.PublicURL != "" { // gate installer self-updates (updates/hostgate.go); same bytes as GET /install.sh
			s.updates.SetHostScript(func() ([]byte, error) {
				return LoadInstallScript(s.deps.InstallScriptPath, s.deps.BundleDir, s.deps.PublicURL)
			})
		}
		if rs, ok := deps.Store.(updates.RolloutStore); ok {
			s.updates.SetRolloutStore(rs) // staged rollout: canary first (rollout.go)
			go func() { // a canary that was deleted can never get healthy; drop it (updates_rollout.go)
				select {
				case <-time.After(15 * time.Second):
				case <-deps.Link.Done():
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				s.pruneDeletedCanaries(ctx)
			}()
		}
		deps.Link.SetHelloHook(s.gatewayBotsHello(busy.hello(s.updates.Hello)))
		go func() {
			ctx, cancel := context.WithCancel(context.Background())
			go func() { <-deps.Link.Done(); cancel() }()
			s.updates.Run(ctx)
		}()
	}
	s.initCloud()
	s.spaCSP = buildSPACSP(inlineScriptHashes())

	mux := http.NewServeMux()

	// Health / readiness.
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": Version})
	})

	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"version": Version, "commit": Commit, "built_at": BuildTime})
	})

	// Public auth endpoints.
	mux.HandleFunc("POST /api/register", s.handleRegister)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)

	// Sessions & account management (server-side revocation).
	mux.Handle("GET /api/sessions", s.auth(s.needAcct(s.handleListSessions)))
	mux.Handle("DELETE /api/sessions/{id}", s.auth(s.needAcct(s.handleDeleteSession)))
	mux.Handle("POST /api/account/password", s.auth(s.needAcct(s.handleChangePassword)))
	mux.Handle("DELETE /api/account", s.auth(s.needAcct(s.handleDeleteAccount)))
	mux.Handle("GET /api/announcements", s.auth(s.needAcct(s.handlePublicAnnouncements)))

	// Admin console (is_admin only). Never exposes secret material.
	mux.Handle("GET /api/admin/stats", s.admin(s.handleAdminStats))
	mux.Handle("GET /api/admin/users", s.admin(s.handleAdminUsers))
	mux.Handle("POST /api/admin/users/{id}/suspend", s.admin(s.handleAdminSuspend(true)))
	mux.Handle("POST /api/admin/users/{id}/unsuspend", s.admin(s.handleAdminSuspend(false)))
	mux.Handle("GET /api/admin/releases", s.admin(s.handleAdminReleases))
	mux.Handle("POST /api/admin/releases/rollback", s.admin(s.handleAdminRollback))
	mux.Handle("POST /api/admin/releases/pin", s.admin(s.handleAdminPin))
	mux.Handle("DELETE /api/admin/releases/pin", s.admin(s.handleAdminUnpin))
	mux.Handle("GET /api/admin/releases/rollout", s.admin(s.handleAdminRollout))
	mux.Handle("PUT /api/admin/releases/rollout", s.admin(s.handleAdminRolloutSet))
	mux.Handle("POST /api/admin/releases/rollout/resume", s.admin(s.handleAdminRolloutResume))
	mux.Handle("POST /api/admin/releases/rollout/skip", s.admin(s.handleAdminRolloutSkip))
	mux.Handle("GET /api/admin/releases/fleet", s.admin(s.handleAdminFleet)) // admin_rollout_status.go
	mux.Handle("GET /api/admin/announcements", s.admin(s.handleAdminListAnnouncements))
	mux.Handle("POST /api/admin/announcements", s.admin(s.handleAdminCreateAnnouncement))
	mux.Handle("PUT /api/admin/announcements/{id}", s.admin(s.handleAdminUpdateAnnouncement))
	mux.Handle("DELETE /api/admin/announcements/{id}", s.admin(s.handleAdminDeleteAnnouncement))

	// Account.
	mux.Handle("GET /api/me", s.auth(http.HandlerFunc(s.handleMe)))
	mux.Handle("GET /api/me/settings", s.auth(http.HandlerFunc(s.handleGetSettings)))
	mux.Handle("PATCH /api/me/settings", s.auth(http.HandlerFunc(s.handlePatchSettings)))
	mux.Handle("GET /api/agent", s.auth(http.HandlerFunc(s.handleGetAgent)))
	mux.Handle("PUT /api/agent", s.auth(http.HandlerFunc(s.handlePutAgent)))

	// Threads.
	mux.Handle("GET /api/threads", s.auth(http.HandlerFunc(s.handleListThreads)))
	mux.Handle("POST /api/threads", s.auth(http.HandlerFunc(s.handleCreateThread)))
	mux.Handle("DELETE /api/threads/{id}", s.auth(http.HandlerFunc(s.handleDeleteThread)))
	mux.Handle("GET /api/threads/{id}/messages", s.auth(http.HandlerFunc(s.handleListMessages)))

	mux.Handle("POST /api/threads/{id}/messages", s.auth(http.HandlerFunc(s.handlePostMessage)))

	// Projects (v2.1).
	mux.Handle("GET /api/projects", s.auth(http.HandlerFunc(s.handleListProjects)))
	mux.Handle("POST /api/projects", s.auth(http.HandlerFunc(s.handleCreateProject)))
	mux.Handle("PUT /api/projects/{id}", s.auth(http.HandlerFunc(s.handleUpdateProject)))
	mux.Handle("PATCH /api/projects/{id}", s.auth(http.HandlerFunc(s.handleUpdateProject)))
	mux.Handle("DELETE /api/projects/{id}", s.auth(http.HandlerFunc(s.handleDeleteProject)))

	// Nodes (user VPSes).
	mux.Handle("GET /api/nodes", s.auth(http.HandlerFunc(s.handleListNodes)))
	mux.Handle("POST /api/nodes", s.auth(http.HandlerFunc(s.handleCreateNode)))
	mux.Handle("POST /api/nodes/join-token", s.auth(http.HandlerFunc(s.handleJoinToken)))
	mux.Handle("POST /api/nodes/{id}/confirm-host", s.auth(http.HandlerFunc(s.handleConfirmHost)))
	mux.Handle("POST /api/nodes/{id}/update", s.auth(http.HandlerFunc(s.handleUpdateNode)))
	mux.Handle("PATCH /api/nodes/{id}", s.auth(http.HandlerFunc(s.handlePatchNode)))
	mux.Handle("DELETE /api/nodes/{id}", s.auth(http.HandlerFunc(s.handleDeleteNode)))

	// Secrets (sealed; the hub never sees plaintext).
	mux.Handle("GET /api/secrets", s.auth(http.HandlerFunc(s.handleListSecrets)))
	mux.Handle("POST /api/secrets", s.auth(http.HandlerFunc(s.handleCreateSecret)))
	mux.Handle("PUT /api/secrets/{id}", s.auth(http.HandlerFunc(s.handleUpdateSecret)))
	mux.Handle("DELETE /api/secrets/{id}", s.auth(http.HandlerFunc(s.handleDeleteSecret)))
	mux.Handle("POST /api/secrets/{id}/test", s.auth(http.HandlerFunc(s.handleTestSecret)))
	mux.Handle("GET /api/models", s.auth(http.HandlerFunc(s.handleListModels)))

	// Files (uploads and agent-created documents).
	s.registerFiles(mux)

	// Connectors (v3.2): OAuth accounts and MCP servers.
	s.registerConnectors(mux)

	// Tasks, schedules, rules.
	mux.Handle("GET /api/tasks", s.auth(http.HandlerFunc(s.handleListTasks)))
	mux.Handle("POST /api/tasks/{id}/stop", s.auth(http.HandlerFunc(s.handleStopTask)))
	mux.Handle("POST /api/tasks/{id}/respond", s.auth(http.HandlerFunc(s.handleRespondTask)))
	s.registerAgents(mux)    // agent panel: subagents of a task (agents.go)
	s.registerFleetView(mux) // GET /api/fleet: servers + live tasks (fleet_view.go)
	mux.Handle("GET /api/schedules", s.auth(http.HandlerFunc(s.handleListSchedules)))
	mux.Handle("POST /api/schedules/{id}/enable", s.auth(http.HandlerFunc(s.handleSetSchedule(true))))
	mux.Handle("POST /api/schedules/{id}/disable", s.auth(http.HandlerFunc(s.handleSetSchedule(false))))
	mux.Handle("GET /api/rules", s.auth(http.HandlerFunc(s.handleGetRules)))
	mux.Handle("PUT /api/rules", s.auth(http.HandlerFunc(s.handlePutRules)))

	// Node daemon (synus-link) endpoints: authenticated by node token, not a session.
	mux.HandleFunc("POST /api/node/register", s.handleNodeRegister)
	mux.Handle("GET /api/node/link", s.nodeAuth(http.HandlerFunc(s.handleNodeLink)))
	mux.HandleFunc("GET /api/node/bundle", s.handleNodeBundle)
	mux.HandleFunc("GET /api/node/link-binary", s.handleLinkBinary)
	mux.HandleFunc("GET /api/node/release", s.handleNodeRelease)
	mux.HandleFunc("GET /install.sh", s.handleInstallScript)

	// v3.3 VPS runtime (docs/SYNUS-API.md "VPS runtime"). Each group lives in
	// its own file so the units building them do not share one route table.
	s.registerNodeInstall(mux)  // nodes_install.go: install report, retry, repair, uninstall.sh
	s.registerNodeFiles(mux)    // node_files.go: attachments to and files from nodes
	s.registerNodeAdmin(mux)    // node_admin.go: agent API proxy, config, logs, restart
	s.registerGatewayBots(mux)  // gatewaybots.go: which bot answers on Telegram / Discord / Slack
	s.registerNodeLLM(mux)      // node_llm.go: hub LLM proxy for nodes
	s.registerSchedulesExt(mux) // schedules_ext.go: schedule CRUD, run now, runs

	// Hub MCP server for servers' agents (connector tools); see mcp.go.
	s.registerMCP(mux)

	// Pools, Private Vault, account security and fleet: one file per unit.
	s.registerPools(mux)           // pools.go: model pools / load balancing
	s.registerPVault(mux)          // pvault.go: Private Vault (ciphertext only)
	s.registerAccountSecurity(mux) // account_security.go: email OTP, TOTP, passkeys
	s.registerFleet(mux)           // fleet.go: multi-server plans and claims
	s.registerMissions(mux)        // missions.go: keep-working missions + chat settings; starts the scheduler
	s.registerDigest(mux)          // digest.go: seen marks, chat digest, unread counts
	s.registerMemory(mux)          // memory.go: shared memory + notes boards (contract 7)
	s.registerBots(mux)            // bots.go: bots, bot folders, DM threads (Phase 1)
	s.registerRoutines(mux)        // routines.go, hooks.go: routines, webhook triggers, usage (Phase 2)
	s.registerChannels(mux)        // channels.go: channels, bot links, node bot messaging (Phase 3)
	s.registerBotRules(mux)        // botrules.go: per-bot rules, connector access, review log, /api/node/review
	s.registerTranscribe(mux)      // transcribe.go: composer voice input (Phase 4)
	s.registerTemplates(mux)       // templates.go: bot templates, gallery, share links (Phase 5)
	s.registerTemplatePacks(mux)   // template_packs.go: setup packs (Phase 7)
	s.registerBoard(mux)           // board.go: task boards, blocked items, node board routes (Phase 6)
	s.registerWorklog(mux)         // worklog.go: GET /api/bots/{id}/worklog
	s.registerBrief(mux)           // brief.go: daily brief, brief settings, scheduler
	s.registerReactions(mux)      // reactions.go: PUT/DELETE /api/messages/{id}/reactions/{emoji}
	s.registerHelperDismiss(mux)  // helperdismiss.go: POST /api/tasks/{id}/dismiss, POST /api/threads/{id}/helpers/dismiss
	s.registerSearch(mux)         // search.go: GET /api/search/messages
	s.registerInbox(mux)           // inbox.go: GET /api/inbox
	s.ensureAutoSource()           // Auto on server runs (chat, missions, follow-ups) lists hub models

	// Sync replay over HTTP and the sync websocket (auth, then hand off to
	// the hub). /ws is kept as an alias of /api/sync.
	mux.Handle("GET /api/events", s.auth(http.HandlerFunc(s.handleEvents)))
	mux.Handle("GET /api/sync", s.auth(http.HandlerFunc(s.handleWS)))
	mux.Handle("GET /ws", s.auth(http.HandlerFunc(s.handleWS)))

	// Catch-all: unknown /api paths get the JSON error shape; everything else
	// is the embedded web app when a build is present.
	spa, haveSPA := webHandler()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if haveSPA && r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/") {
			spa.ServeHTTP(w, r)
			return
		}
		writeErrCode(w, http.StatusNotFound, "not_found", "no such endpoint")
	})

	return s.withCommon(mux)
}

// ---- context plumbing ----

type ctxKey int

const (
	userIDKey ctxKey = iota
	sessionIDKey
	flagsKey
)

func userIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(userIDKey).(string)
	return id
}

// sessionIDFrom is the server-side session id of the request ("" for a
// stateless token).
func sessionIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(sessionIDKey).(string)
	return id
}

// flagsFrom returns the caller's account flags (zero without an account store).
func flagsFrom(ctx context.Context) accountstore.Flags {
	f, _ := ctx.Value(flagsKey).(accountstore.Flags)
	return f
}

// requestToken returns the session token and whether it came from the cookie.
// An Authorization bearer header wins over the cookie.
func requestToken(r *http.Request) (string, bool) {
	if t, ok := bearerToken(r.Header.Get("Authorization")); ok {
		return t, false
	}
	if c, err := r.Cookie(SessionCookie); err == nil {
		return c.Value, true
	}
	return "", false
}

// auth is middleware that requires a valid user session and injects the
// userID (plus session id and account flags) into the request context. The
// token comes from the Authorization bearer header (scripts) or the HttpOnly
// synus_session cookie (browser). Cookie-authenticated mutations must also
// pass csrfSafe.
//
// With an account store wired, the token must be bound to a live server-side
// session: logout, DELETE /api/sessions/{id}, a password change, suspension
// or account deletion revoke it immediately.
func (s *server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, fromCookie := requestToken(r)
		if token == "" {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing session token")
			return
		}
		userID, _, sid, err := s.signer.verifySession(token)
		if err != nil {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid session")
			return
		}
		if fromCookie && !csrfSafe(r) {
			writeErrCode(w, http.StatusForbidden, "csrf_rejected", "cross-site request rejected")
			return
		}
		ctx := context.WithValue(r.Context(), userIDKey, userID)
		if s.acct != nil {
			if sid == "" {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "session expired; sign in again")
				return
			}
			sess, flags, err := s.acct.LookupSession(r.Context(), sid)
			if err != nil && !errors.Is(err, accountstore.ErrNotFound) {
				writeErr(w, http.StatusInternalServerError, "could not verify session")
				return
			}
			if err != nil || sess.UserID != userID {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "session revoked")
				return
			}
			if time.Since(sess.CreatedAt) > sessionTTL {
				writeErrCode(w, http.StatusUnauthorized, "unauthorized", "session expired; sign in again")
				return
			}
			if flags.Suspended {
				writeErrCode(w, http.StatusForbidden, "account_suspended", "this account is suspended")
				return
			}
			s.touchSession(r.Context(), sess)
			ctx = context.WithValue(ctx, sessionIDKey, sid)
			ctx = context.WithValue(ctx, flagsKey, flags)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// csrfHeader must accompany every cookie-authenticated state-changing request.
// A custom header cannot be attached to a cross-origin request without a CORS
// preflight, which this server never grants.
const csrfHeader = "X-Synus-CSRF"

// csrfSafe applies CSRF checks to cookie-authenticated requests, on top of the
// SameSite=Strict cookie. Safe methods pass. State-changing requests must
// carry "X-Synus-CSRF: 1", must not be marked cross-site/same-site by Fetch
// Metadata, and, when an Origin header is present, it must match Host.
func csrfSafe(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if r.Header.Get(csrfHeader) != "1" {
		return false
	}
	return originOK(r)
}

// originOK reports whether the request's Origin (if any) matches its Host and
// Fetch Metadata does not flag it as coming from another site.
func originOK(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

// trustProxy is set from SYNUS_TRUST_PROXY=1 when synus-hub sits behind
// exactly one reverse proxy that appends the real client to X-Forwarded-For
// (Coolify's Traefik does). Without it the per-IP login limiter would see only
// the proxy's address and throttle every user together.
var trustProxy = envcfg.Get("SYNUS_TRUST_PROXY") == "1"

// clientIP returns the client address used for per-IP rate limiting. By
// default it is the direct peer (forwarding headers are client-controlled).
// With SYNUS_TRUST_PROXY=1 it is the RIGHTMOST X-Forwarded-For entry: the one
// the trusted proxy itself appended, which a client cannot forge.
func clientIP(r *http.Request) string {
	if trustProxy {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---- JSON helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

// writeErr writes the contract error shape with a code derived from status.
func writeErr(w http.ResponseWriter, status int, msg string) {
	writeErrCode(w, status, defaultErrCode(status), msg)
}

// writeErrCode writes the contract error shape {"error":{"code","message"}}.
func writeErrCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

// writeErrDetail writes the contract error shape with extra fields next to
// code and message, e.g. wire.NoServerReady for 409 no_server_ready:
// {"error":{"code","message","reason","cloud_available",...}}. detail must
// marshal to a JSON object; its "code"/"message" keys are ignored.
func writeErrDetail(w http.ResponseWriter, status int, code, msg string, detail any) {
	e := map[string]any{}
	if detail != nil {
		if b, err := json.Marshal(detail); err == nil {
			_ = json.Unmarshal(b, &e)
		}
	}
	e["code"], e["message"] = code, msg
	writeJSON(w, status, map[string]any{"error": e})
}

// writeNoServerReady answers 409 no_server_ready (decision 3: never fall back
// to the cloud silently; the panel asks the user).
func writeNoServerReady(w http.ResponseWriter, msg string, d wire.NoServerReady) {
	writeErrDetail(w, http.StatusConflict, wire.CodeNoServerReady, msg, d)
}

// notImplemented answers 501 not_implemented (route registered, feature not built yet).
func notImplemented(w http.ResponseWriter, _ *http.Request) {
	writeErrCode(w, http.StatusNotImplemented, wire.CodeNotImplemented, "not implemented yet")
}

// defaultErrCode maps an HTTP status to a snake_case error code.
func defaultErrCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "conflict"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusServiceUnavailable:
		return "unavailable"
	}
	if status >= 500 {
		return "internal"
	}
	return "error"
}

// decodeJSON reads a JSON body with a sane size limit for the modest VPS and
// rejects unknown fields (strict: used for our own control-plane payloads).
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "invalid JSON body: "+err.Error())
		return false
	}
	return true
}
