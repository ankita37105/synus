package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/nexus/engine/internal/contracts"
	"github.com/nexus/engine/internal/payments"
)

// WSServer is the sync websocket seam. It is declared locally (rather than
// importing the sync package) so httpapi can be built and tested on its own;
// the sync hub satisfies this at wiring time.
type WSServer interface {
	ServeWS(w http.ResponseWriter, r *http.Request, userID string, store contracts.Store) error
}

// Deps are the collaborators the HTTP layer needs. All are interfaces so the
// package stays decoupled from concrete implementations.
type Deps struct {
	Store      contracts.Store
	Gateway    contracts.Gateway
	Supervisor contracts.Supervisor
	Embedder   contracts.Embedder
	WS         WSServer

	// TokenSecret signs session tokens. Optional: a random per-process secret
	// is used when empty (tokens then reset on restart).
	TokenSecret []byte

	// Publish optionally fans a freshly appended event out to live websocket
	// clients of userID. Nil-safe: when unset, clients still receive events by
	// replaying the persisted log via GET /api/events / the WS hub.
	Publish func(userID string, e contracts.SyncEvent)

	// Orders persists payment orders. Optional: nil disables paid checkout.
	Orders contracts.OrderStore
	// Payments are the configured payment gateways (Razorpay, NOWPayments).
	// Empty = payments dormant; checkout then returns 503 (or the dev grant).
	Payments []payments.Provider
}

// server carries resolved dependencies for the handlers.
type server struct {
	deps   Deps
	signer *tokenSigner

	// worker holds the in-process queue + liveness state backing the
	// /api/worker/* surface the Python nx_worker polls.
	worker *workerHub
	// vps keeps the latest provisioning seam state per user (in-memory; the
	// real provisioner, when it lands, owns the control.db vps_nodes table).
	vps *vpsRegistry

	// workerToken is the shared secret (NX_WORKER_TOKEN) a worker presents at
	// POST /api/worker/login. Empty disables worker login (503).
	workerToken string
	// workerUserID is the server-configured user a logged-in worker acts as
	// (NX_WORKER_USER_ID). It is NEVER taken from the worker's request, because
	// a client-supplied user id flows into a per-user vault filename and would
	// otherwise be a path-traversal (see docs/SECURITY.md §tenant isolation).
	workerUserID string

	// loginLimiter throttles POST /api/login and POST /api/worker/login per
	// client IP and per account to slow credential brute force.
	loginLimiter *rateLimiter
	// checkoutLimiter caps checkouts per user (each creates a provider object).
	checkoutLimiter *rateLimiter
}

// New builds the HTTP handler for nx-hub: REST API, auth, metered gateway, the
// sync websocket upgrade, and (optionally) the embedded web panel at /.
func New(deps Deps) http.Handler {
	s := &server{
		deps:            deps,
		signer:          newTokenSigner(deps.TokenSecret),
		worker:          newWorkerHub(),
		vps:             newVPSRegistry(),
		workerToken:     os.Getenv("NX_WORKER_TOKEN"),
		workerUserID:    os.Getenv("NX_WORKER_USER_ID"),
		loginLimiter:    newRateLimiter(loginMaxAttempts, loginWindow, loginMaxKeys),
		checkoutLimiter: newRateLimiter(checkoutMaxPerWindow, checkoutWindow, loginMaxKeys),
	}

	mux := http.NewServeMux()

	// Health / readiness.
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Public auth endpoints.
	mux.HandleFunc("POST /api/register", s.handleRegister)
	mux.HandleFunc("POST /api/login", s.handleLogin)

	// Authenticated REST endpoints.
	mux.Handle("GET /api/threads", s.auth(http.HandlerFunc(s.handleThreads)))
	mux.Handle("GET /api/events", s.auth(http.HandlerFunc(s.handleEvents)))

	// Keys: save (BYOK/nexus), list (no secrets), delete (scoped to the user).
	mux.Handle("POST /api/keys", s.auth(http.HandlerFunc(s.handleSaveKey)))
	mux.Handle("GET /api/keys", s.auth(http.HandlerFunc(s.handleListKeys)))
	mux.Handle("DELETE /api/keys/{id}", s.auth(http.HandlerFunc(s.handleDeleteKey)))

	// Billing: balance, the virtual nexus key, and credit-pack checkout.
	mux.Handle("GET /api/billing/balance", s.auth(http.HandlerFunc(s.handleBalance)))
	mux.Handle("GET /api/billing/key", s.auth(http.HandlerFunc(s.handleGetVirtualKey)))
	mux.Handle("POST /api/billing/key", s.auth(http.HandlerFunc(s.handleRotateVirtualKey)))
	mux.Handle("POST /api/billing/checkout", s.auth(http.HandlerFunc(s.handleCheckout)))
	mux.Handle("GET /api/billing/gateways", s.auth(http.HandlerFunc(s.handleGateways)))
	mux.Handle("GET /api/billing/orders", s.auth(http.HandlerFunc(s.handleListOrders)))
	mux.Handle("GET /api/billing/orders/{id}", s.auth(http.HandlerFunc(s.handleGetOrder)))
	// Provider webhooks: unauthenticated, verified by provider HMAC signature.
	mux.HandleFunc("POST /api/billing/webhook/{provider}", s.handleWebhook)

	// Sub-agent run: plan a goal into a DAG and execute it, streaming its
	// SyncEvents into the caller's sync log.
	mux.Handle("POST /api/agents/run", s.auth(http.HandlerFunc(s.handleAgentsRun)))

	// VPS "cloud brain" seam: register intent (POST) and read current (GET).
	mux.Handle("GET /api/vps", s.auth(http.HandlerFunc(s.handleGetVPS)))
	mux.Handle("POST /api/vps", s.auth(http.HandlerFunc(s.handleVPS)))

	// Worker surface polled by the Python nx_worker. Login authenticates with
	// the shared NX_WORKER_TOKEN; the rest use the issued session (access) token.
	mux.HandleFunc("POST /api/worker/login", s.handleWorkerLogin)
	// These require a worker-scoped ("w") token; user sessions are refused.
	mux.Handle("GET /api/worker/tasks/next", s.workerAuth(http.HandlerFunc(s.handleWorkerNextTask)))
	mux.Handle("POST /api/worker/events", s.workerAuth(http.HandlerFunc(s.handleWorkerEvents)))
	mux.Handle("POST /api/worker/heartbeat", s.workerAuth(http.HandlerFunc(s.handleWorkerHeartbeat)))

	// OpenAI-compatible metered gateway.
	mux.Handle("POST /v1/chat/completions", s.auth(http.HandlerFunc(s.handleChatCompletions)))

	// Sync websocket (auth, then hand off to the hub).
	mux.Handle("GET /ws", s.auth(http.HandlerFunc(s.handleWS)))

	// Embedded web panel (optional) at /.
	if h, ok := webHandler(); ok {
		mux.Handle("GET /", h)
	}

	return withCommon(mux)
}

// ---- context plumbing ----

type ctxKey int

const userIDKey ctxKey = 0

func userIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(userIDKey).(string)
	return id
}

// auth is middleware that requires a valid user-scoped ("u") session token and
// injects the userID into the request context. The token is read from the
// Authorization bearer header or, for browser/websocket convenience, the
// "nx_session" cookie. Worker-scoped tokens are rejected here.
func (s *server) auth(next http.Handler) http.Handler {
	return s.authScope(scopeUser, next)
}

// workerAuth is the /api/worker/* variant of auth: it only accepts
// worker-scoped ("w") tokens.
func (s *server) workerAuth(next http.Handler) http.Handler {
	return s.authScope(scopeWorker, next)
}

func (s *server) authScope(scope string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := ""
		fromCookie := false
		if t, ok := bearerToken(r.Header.Get("Authorization")); ok {
			token = t
		} else if c, err := r.Cookie("nx_session"); err == nil {
			token = c.Value
			fromCookie = true
		}
		if token == "" {
			writeErr(w, http.StatusUnauthorized, "missing session token")
			return
		}
		userID, tokScope, err := s.signer.verifyScoped(token)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "invalid session")
			return
		}
		// The route decides the required scope; additionally a worker token
		// must never pass outside /api/worker/* (defence in depth).
		isWorkerPath := strings.HasPrefix(r.URL.Path, "/api/worker/")
		if tokScope != scope || (tokScope == scopeWorker && !isWorkerPath) {
			writeErr(w, http.StatusForbidden, "token scope not permitted for this endpoint")
			return
		}
		if fromCookie && !csrfSafe(r) {
			writeErr(w, http.StatusForbidden, "cross-site request rejected")
			return
		}
		ctx := context.WithValue(r.Context(), userIDKey, userID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// csrfSafe applies CSRF checks to cookie-authenticated requests. Safe methods
// pass. State-changing requests must declare Content-Type application/json
// (which a cross-site HTML form cannot send without a CORS preflight) and,
// when an Origin header is present, it must match the request Host.
func csrfSafe(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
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

// trustProxy is set from NX_TRUST_PROXY=1 when nx-hub sits behind exactly one
// reverse proxy that appends the real client to X-Forwarded-For (Coolify's
// Traefik does). Without it the per-IP login limiter would see only the
// proxy's address and throttle every user together.
var trustProxy = os.Getenv("NX_TRUST_PROXY") == "1"

// clientIP returns the client address used for per-IP rate limiting. By
// default it is the direct peer (forwarding headers are client-controlled).
// With NX_TRUST_PROXY=1 it is the RIGHTMOST X-Forwarded-For entry: the one the
// trusted proxy itself appended, which a client cannot forge.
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

// withCommon applies panic recovery and baseline headers to every response.
func withCommon(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("httpapi: panic: %v", rec)
				writeErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// ---- JSON helpers ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"message": msg}})
}

// decodeJSON reads a JSON body with a sane size limit for the modest VPS and
// rejects unknown fields (strict: used for our own control-plane payloads).
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeBody(w, r, dst, true)
}

// decodeJSONLenient ignores unknown fields — used for the OpenAI-compatible
// gateway, whose clients send many extra params (temperature, max_tokens, …).
func decodeJSONLenient(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeBody(w, r, dst, false)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any, strict bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB
	dec := json.NewDecoder(r.Body)
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}
