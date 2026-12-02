package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/llm/pool"
)

// Hub LLM proxy (decision 2, docs/SYNUS-API.md "Hub LLM proxy"): a node calls
// OpenAI- and Anthropic-compatible endpoints; the hub forwards to the user's
// hub-stored key, so keys never leave the hub.
//
// Credential: the agent is untrusted code, and its config.yaml carries the key it
// uses here, so that key must not be the node token (which is the node's full
// identity: link websocket, files, installs). The link instead fetches an
// LLM-only token ("snl_...") with POST /api/node/llm-token (authenticated by the
// node token) and writes that. The LLM token is derived, not stored: it embeds
// the sha256 of the node token and an HMAC over it keyed from the hub secret, so
// it dies when the node token rotates or the node is deleted, and it is rejected
// by every other /api/node/* route and the websocket (which only accept the real
// node token). The proxy routes accept ONLY the LLM token.
//
// Headers: X-Synus-Secret-Id picks the key (default: the owner's first hub key),
// X-Synus-Task-Id names the run (it must be a running or waiting task on the
// calling node). The token may be sent as "Authorization: Bearer" or, for
// Anthropic clients, in x-api-key. When the node asks for the wire style the
// key's provider speaks the request is forwarded as-is (SSE passes straight
// through); otherwise chat completions and messages are translated through the
// llm package. The responses API is only available for providers that offer it.
//
// Abuse limits: a per-node per-minute rate limit and a per-user daily request
// budget (SYNUS_NODE_LLM_DAILY_BUDGET, default 50000) are checked before the body
// is read; bodies are capped at 8 MiB; every call writes one audit log line.

const (
	nodeLLMMaxBody   = 8 << 20
	nodeLLMRateLimit = 3000 // requests per node per minute
	nodeLLMRateKeys  = 4096

	llmTokenPrefix       = "snl_"
	nodeLLMDefaultBudget = 50000 // requests per user per UTC day

	// nodeLLMBudgetMsg is shown to the agent (and so the user) when the daily budget is used up.
	nodeLLMBudgetMsg = "Daily model limit reached for hub keys. Add your own key on the server, or wait until 00:00 UTC."
)

var secretIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s *server) registerNodeLLM(mux *http.ServeMux) {
	mux.Handle("POST /api/node/llm-token", s.nodeAuth(http.HandlerFunc(s.handleNodeLLMToken)))
	mux.Handle("GET /api/node/llm/openai/v1/models", s.nodeLLMAuth(s.handleNodeLLMModels))
	mux.Handle("POST /api/node/llm/openai/v1/chat/completions", s.nodeLLMAuth(s.handleNodeLLMChat))
	mux.Handle("POST /api/node/llm/openai/v1/responses", s.nodeLLMAuth(s.handleNodeLLMResponses))
	mux.Handle("POST /api/node/llm/anthropic/v1/messages", s.nodeLLMAuth(s.handleNodeLLMMessages))
}

// ---- LLM-only credential ----

// llmTokenKey is the HMAC key for LLM tokens, derived from the hub's token secret
// so session tokens and LLM tokens can never be confused.
func (s *server) llmTokenKey() []byte {
	m := hmac.New(sha256.New, s.signer.secret)
	m.Write([]byte("synus/node-llm-token/v1"))
	return m.Sum(nil)
}

func (s *server) llmTokenSig(tokenHash string) string {
	m := hmac.New(sha256.New, s.llmTokenKey())
	m.Write([]byte(tokenHash))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// mintLLMToken derives the LLM-only token for the node token whose sha256 is tokenHash.
func (s *server) mintLLMToken(tokenHash string) string {
	return llmTokenPrefix + base64.RawURLEncoding.EncodeToString([]byte(tokenHash)) + "." + s.llmTokenSig(tokenHash)
}

// parseLLMToken verifies the signature and returns the node token hash it embeds.
func (s *server) parseLLMToken(tok string) (string, bool) {
	rest, ok := strings.CutPrefix(tok, llmTokenPrefix)
	if !ok {
		return "", false
	}
	enc, sig, ok := strings.Cut(rest, ".")
	if !ok {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || len(raw) != sha256.Size*2 {
		return "", false
	}
	h := string(raw)
	if _, err := hex.DecodeString(h); err != nil {
		return "", false
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(s.llmTokenSig(h))) != 1 {
		return "", false
	}
	return h, true
}

// handleNodeLLMToken (POST /api/node/llm-token, node token) hands the link the
// LLM-only credential to put in the agent's config. Idempotent per node token.
func (s *server) handleNodeLLMToken(w http.ResponseWriter, r *http.Request) {
	tok, _ := bearerToken(r.Header.Get("Authorization"))
	writeJSON(w, http.StatusOK, map[string]string{"token": s.mintLLMToken(hashToken(tok))})
}

// nodeLLMAuth authenticates a proxy call by its LLM token (Authorization bearer
// or x-api-key). Node tokens are refused here by design.
func (s *server) nodeLLMAuth(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wireName := wireOpenAI
		if strings.Contains(r.URL.Path, "/anthropic/") {
			wireName = wireAnthropic
		}
		tok, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			tok = strings.TrimSpace(r.Header.Get("x-api-key"))
		}
		if tok == "" || len(tok) > maxScopedTokenLen {
			llmErr(w, wireName, http.StatusUnauthorized, "unauthorized", "missing model token")
			return
		}
		if strings.HasPrefix(tok, scopedTokenPrefix) {
			n, c, code, msg := s.authScopedLLM(r, tok)
			if code != 0 {
				llmErr(w, wireName, code, "unauthorized", msg)
				return
			}
			if !s.llmOwnerOK(w, r, wireName, n.UserID) {
				return
			}
			ctx := context.WithValue(context.WithValue(r.Context(), nodeKey, n), claimsCtxKey{}, c)
			h(w, r.WithContext(ctx))
			return
		}
		if len(tok) > 256 {
			llmErr(w, wireName, http.StatusUnauthorized, "unauthorized", "missing model token")
			return
		}
		th, ok := s.parseLLMToken(tok)
		if !ok {
			llmErr(w, wireName, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		n, err := s.deps.Store.NodeByTokenHash(r.Context(), th)
		if err != nil {
			llmErr(w, wireName, http.StatusUnauthorized, "unauthorized", "invalid model token")
			return
		}
		if !s.llmOwnerOK(w, r, wireName, n.UserID) {
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), nodeKey, n)))
	})
}

// llmOwnerOK refuses calls for a suspended owner.
func (s *server) llmOwnerOK(w http.ResponseWriter, r *http.Request, wireName, userID string) bool {
	if s.acct == nil {
		return true
	}
	flags, err := s.acct.UserFlags(r.Context(), userID)
	if err != nil {
		llmErr(w, wireName, http.StatusInternalServerError, "internal", "could not verify node owner")
		return false
	}
	if flags.Suspended {
		llmErr(w, wireName, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
		return false
	}
	return true
}

var nodeLLMLimiters sync.Map // *server -> Limiter

func (s *server) nodeLLMLimiter() Limiter {
	if l, ok := nodeLLMLimiters.Load(s); ok {
		return l.(Limiter)
	}
	var l Limiter
	if s.deps.NewLimiter != nil {
		l = s.deps.NewLimiter("node_llm", nodeLLMRateLimit, time.Minute)
	}
	if l == nil {
		l = newRateLimiter(nodeLLMRateLimit, time.Minute, nodeLLMRateKeys)
	}
	act, _ := nodeLLMLimiters.LoadOrStore(s, l)
	return act.(Limiter)
}

// ---- daily budget ----

// llmBudget counts proxy calls per user per UTC day in memory. It is the
// fallback when the store cannot persist the counter (or a DB call fails); a
// restart resets it.
type llmBudget struct {
	mu  sync.Mutex
	day string
	n   map[string]int
}

var llmBudgets sync.Map // *server -> *llmBudget

// llmUsageStore is the optional store method that persists the daily counter
// (table llm_usage_daily) so restarts and replicas agree. It adds n to the
// user's count for day ("2006-01-02", UTC) and returns the new total.
type llmUsageStore interface {
	IncrLLMUsage(ctx context.Context, userID, day string, n int64) (int64, error)
}

// nodeLLMBudgetFn is the per-user request budget per UTC day; tests override it.
var nodeLLMBudgetFn = func() int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("SYNUS_NODE_LLM_DAILY_BUDGET"))); err == nil && v > 0 {
		return v
	}
	return nodeLLMDefaultBudget
}

// spendLLMBudget counts one call for user and reports whether it is within budget.
// The persisted counter is used when the store has one; on error (or without
// it) the in-memory counter decides.
func (s *server) spendLLMBudget(ctx context.Context, user string) bool {
	return s.spendLLMBudgetBot(ctx, user, "")
}

// spendLLMBudgetBot is spendLLMBudget that also attributes the request to the
// bot (contracts.BotUsageStore); the daily budget stays per user across bots.
func (s *server) spendLLMBudgetBot(ctx context.Context, user, bot string) bool {
	day := time.Now().UTC().Format("2006-01-02")
	limit := int64(nodeLLMBudgetFn())
	if bu, ok := any(s.deps.Store).(contracts.BotUsageStore); ok && bu != nil {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		n, err := bu.AddBotLLMUsage(dctx, user, bot, day, 1, 0, 0)
		cancel()
		if err == nil {
			return n <= limit
		}
		log.Printf("node_llm: usage counter for user=%s failed, using in-memory count: %v", user, err)
	}
	if us, ok := any(s.deps.Store).(llmUsageStore); ok && us != nil {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		n, err := us.IncrLLMUsage(dctx, user, day, 1)
		cancel()
		if err == nil {
			return n <= limit
		}
		log.Printf("node_llm: usage counter for user=%s failed, using in-memory count: %v", user, err)
	}
	v, _ := llmBudgets.LoadOrStore(s, &llmBudget{n: map[string]int{}})
	b := v.(*llmBudget)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.day != day {
		b.day, b.n = day, map[string]int{}
	}
	if int64(b.n[user]) >= limit {
		return false
	}
	b.n[user]++
	return true
}

// wire names for error shapes.
const (
	wireOpenAI    = "openai"
	wireAnthropic = "anthropic"
)

func llmErr(w http.ResponseWriter, wireName string, status int, code, msg string) {
	if wireName == wireAnthropic {
		writeJSON(w, status, map[string]any{"type": "error", "error": map[string]string{"type": code, "message": msg}})
		return
	}
	writeJSON(w, status, map[string]any{"error": map[string]string{"message": msg, "type": "synus_error", "code": code}})
}

// llmRecorder wraps the response writer to capture the status for the audit line.
type llmRecorder struct {
	http.ResponseWriter
	status int
	secret string
	model  string
	// bot is the bot the task belongs to (usage metering); addTokens records
	// the model tokens of a finished call against it. Both may be unset.
	bot       string
	addTokens func(in, out int)
}

// recBot is the metering bot of a request's recorder ("" when unknown).
func recBot(w http.ResponseWriter) string {
	if rec, ok := w.(*llmRecorder); ok {
		return rec.bot
	}
	return ""
}

func noteTokens(w http.ResponseWriter, u llm.Usage) {
	if rec, ok := w.(*llmRecorder); ok && rec.addTokens != nil && (u.InputTokens > 0 || u.OutputTokens > 0) {
		rec.addTokens(u.InputTokens, u.OutputTokens)
	}
}

// llmBotFor names the bot a proxy request is for: the task's bot (from the
// scoped token or X-Synus-Task-Id), else its thread's bot, else the default bot.
func (s *server) llmBotFor(r *http.Request, userID string) string {
	if _, ok := any(s.deps.Store).(contracts.BotUsageStore); !ok {
		return ""
	}
	taskID := ""
	if cl, ok := claimsFrom(r); ok {
		taskID = cl.Task
	} else {
		taskID = strings.TrimSpace(r.Header.Get("X-Synus-Task-Id"))
	}
	ctx := r.Context()
	if taskID != "" {
		if t, err := s.deps.Store.GetTask(ctx, userID, taskID); err == nil {
			if t.BotID != "" {
				return t.BotID
			}
			if t.ThreadID != "" {
				if th, err := s.deps.Store.GetThread(ctx, userID, t.ThreadID); err == nil && th.BotID != "" {
					return th.BotID
				}
			}
		}
	}
	return s.defaultBotID(ctx, userID)
}

func (w *llmRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *llmRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *llmRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *llmRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// llmAuditf is the audit sink (one line per call; tests replace it).
var llmAuditf = log.Printf

// llmBegin runs the checks that must precede reading the body (per-node rate
// limit, per-user daily budget) and returns a recording writer plus the function
// that emits the audit line (call it with defer). ok is false when a rejection
// has already been written.
func (s *server) llmBegin(w http.ResponseWriter, r *http.Request, wireName string) (*llmRecorder, func(), bool) {
	node := nodeFrom(r.Context())
	if !s.nodeLLMLimiter().Allow("node:" + node.ID) {
		w.Header().Set("Retry-After", "30")
		llmErr(w, wireName, http.StatusTooManyRequests, "rate_limited", "too many model requests from this server; slow down")
		llmAuditf("node_llm user=%s node=%s secret=- model=- status=429 reason=rate_limited", node.UserID, node.ID)
		return nil, nil, false
	}
	bot := s.llmBotFor(r, node.UserID)
	if !s.spendLLMBudgetBot(r.Context(), node.UserID, bot) {
		w.Header().Set("Retry-After", strconv.Itoa(secondsToUTCMidnight(time.Now())))
		llmErr(w, wireName, http.StatusTooManyRequests, "daily_budget_exceeded", nodeLLMBudgetMsg)
		llmAuditf("node_llm user=%s node=%s secret=- model=- status=429 reason=daily_budget", node.UserID, node.ID)
		return nil, nil, false
	}
	rec := &llmRecorder{ResponseWriter: w, bot: bot}
	if bu, ok := any(s.deps.Store).(contracts.BotUsageStore); ok && bot != "" {
		user := node.UserID
		rec.addTokens = func(in, out int) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := bu.AddBotLLMUsage(ctx, user, bot, time.Now().UTC().Format("2006-01-02"), 0, int64(in), int64(out)); err != nil {
				log.Printf("node_llm: bot token usage: %v", err)
			}
		}
	}
	return rec, func() {
		st := rec.status
		if st == 0 {
			st = http.StatusOK
		}
		llmAuditf("node_llm user=%s node=%s secret=%s model=%s status=%d", node.UserID, node.ID, dash(rec.secret), dash(rec.model), st)
	}, true
}

// secondsToUTCMidnight is how long until the daily budget resets (at least 1).
func secondsToUTCMidnight(now time.Time) int {
	u := now.UTC()
	next := time.Date(u.Year(), u.Month(), u.Day()+1, 0, 0, 0, 0, time.UTC)
	if d := int(next.Sub(u).Seconds()); d > 0 {
		return d
	}
	return 1
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r == 0x7f {
			return '_'
		}
		return r
	}, s)
}

// noteModel records the requested model (or the key's default) for the audit line.
func noteModel(w http.ResponseWriter, body []byte, meta hubkeys.Meta) {
	rec, ok := w.(*llmRecorder)
	if !ok {
		return
	}
	var in struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &in)
	rec.model = in.Model
	if rec.model == "" {
		rec.model = hubkeys.ModelOrDefault(meta)
	}
	if len(rec.model) > 80 {
		rec.model = rec.model[:80]
	}
}

// llmTarget is a resolved, authorized hub key.
type llmTarget struct {
	secretID string
	meta     hubkeys.Meta
	key      string
	baseURL  string
	style    string
}

// resolveLLM authorizes the call against the node's owner: the task (when named)
// is a running or waiting task on this node, and the secret belongs to the owner
// and is a hub-stored model key.
func (s *server) resolveLLM(w http.ResponseWriter, r *http.Request, wireName string) (*llmTarget, bool) {
	node := nodeFrom(r.Context())
	if _, ok := s.deps.HubKeys.(hubkeys.Revealer); s.deps.HubKeys == nil || !ok {
		llmErr(w, wireName, http.StatusServiceUnavailable, "hub_keys_unavailable", "this hub does not store model keys")
		return nil, false
	}
	ctx := r.Context()
	secretID := strings.TrimSpace(r.Header.Get("X-Synus-Secret-Id"))
	if secretID != "" && !secretIDRe.MatchString(secretID) {
		llmErr(w, wireName, http.StatusBadRequest, "invalid_secret_id", "invalid X-Synus-Secret-Id")
		return nil, false
	}
	cl, scoped := claimsFrom(r)
	if scoped && secretID == "tk_"+cl.Task {
		secretID = "" // the link's per-task provider names the task, not a key: the token's own scope decides
	}
	if taskID := strings.TrimSpace(r.Header.Get("X-Synus-Task-Id")); taskID != "" {
		if scoped && taskID != cl.Task {
			llmErr(w, wireName, http.StatusForbidden, "task_not_allowed", "this model token belongs to another task")
			return nil, false
		}
		t, err := s.deps.Store.GetTask(ctx, node.UserID, taskID)
		if err != nil || t.NodeID != node.ID {
			llmErr(w, wireName, http.StatusForbidden, "task_not_on_node", "that task does not belong to this server")
			return nil, false
		}
		if !s.taskAllowsLLM(t, time.Now()) {
			llmErr(w, wireName, http.StatusForbidden, "task_not_active", "that task is not running")
			return nil, false
		}
		if secretID == "" && !scoped {
			secretID = t.ModelSecretID
		}
	}
	if scoped && secretID == "" {
		secretID = cl.Secret
		if secretID == "" {
			secretID = s.firstPoolSecret(ctx, node.UserID, cl.Pool)
		}
	}
	if secretID == "" {
		id, found, err := s.deps.HubKeys.Default(ctx, node.UserID)
		if err != nil {
			llmErr(w, wireName, http.StatusInternalServerError, "internal", "could not look up the model key")
			return nil, false
		}
		if !found {
			llmErr(w, wireName, http.StatusNotFound, "no_hub_key", "no hub-stored model key; add one in the Synus panel")
			return nil, false
		}
		secretID = id
	}
	if !s.secretInScope(w, r, wireName, node, secretID) {
		return nil, false
	}
	t, rf := s.targetFor(ctx, node.UserID, secretID)
	if rf != nil {
		llmErr(w, wireName, rf.status, rf.code, rf.msg)
		return nil, false
	}
	if rec, ok := w.(*llmRecorder); ok {
		rec.secret = secretID
	}
	return t, true
}

// resolveFail is a failure to turn a secret id into a usable target.
type resolveFail struct {
	status    int
	code, msg string
}

// targetFor decrypts the user's hub-stored key and its endpoint. The caller
// has already checked that the node may use secretID.
func (s *server) targetFor(ctx context.Context, userID, secretID string) (*llmTarget, *resolveFail) {
	rev, ok := s.deps.HubKeys.(hubkeys.Revealer)
	if s.deps.HubKeys == nil || !ok {
		return nil, &resolveFail{http.StatusServiceUnavailable, "hub_keys_unavailable", "this hub does not store model keys"}
	}
	meta, key, err := rev.Reveal(ctx, userID, secretID)
	switch {
	case errors.Is(err, contracts.ErrNotFound):
		return nil, &resolveFail{http.StatusNotFound, "secret_not_found", "model key not found"}
	case errors.Is(err, hubkeys.ErrNotHubSecret):
		return nil, &resolveFail{http.StatusBadRequest, "not_hub_key", "that model key is not stored on the hub"}
	case err != nil:
		return nil, &resolveFail{http.StatusBadGateway, "key_unavailable", "the stored key could not be used; re-enter it in the panel"}
	}
	base, style, err := hubkeys.Endpoint(meta)
	if err != nil {
		return nil, &resolveFail{http.StatusBadRequest, "invalid_key_config", err.Error()}
	}
	return &llmTarget{secretID: secretID, meta: meta, key: key, baseURL: base, style: style}, nil
}

func readLLMBody(w http.ResponseWriter, r *http.Request, wireName string) ([]byte, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, nodeLLMMaxBody))
	if err != nil {
		llmErr(w, wireName, http.StatusRequestEntityTooLarge, "body_too_large", "request body too large or unreadable")
		return nil, false
	}
	return clampMaxTokens(b), true
}

// nodeLLMMaxTokensCeiling caps the output-token limit a node may request.
const nodeLLMMaxTokensCeiling = 32000

// clampMaxTokens lowers max_tokens / max_completion_tokens / max_output_tokens
// to the ceiling when present and larger; absent or smaller values are untouched.
func clampMaxTokens(b []byte) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return b
	}
	changed := false
	for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		raw, ok := m[k]
		if !ok {
			continue
		}
		var f float64
		if json.Unmarshal(raw, &f) == nil && f > nodeLLMMaxTokensCeiling {
			m[k] = json.RawMessage(strconv.Itoa(nodeLLMMaxTokensCeiling))
			changed = true
		}
	}
	if !changed {
		return b
	}
	if out, err := json.Marshal(m); err == nil {
		return out
	}
	return b
}

// ---- models ----

func (s *server) handleNodeLLMModels(w0 http.ResponseWriter, r *http.Request) {
	w, done, ok := s.llmBegin(w0, r, wireOpenAI)
	if !ok {
		return
	}
	defer done()
	t, ok := s.resolveLLM(w, r, wireOpenAI)
	if !ok {
		return
	}
	models, err := s.deps.HubKeys.Models(r.Context(), nodeFrom(r.Context()).UserID, t.secretID)
	if err != nil {
		// The list is advisory: fall back to the key's default model.
		models = nil
		if m := hubkeys.ModelOrDefault(t.meta); m != "" {
			models = []string{m}
		}
	}
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{"id": m, "object": "model", "owned_by": t.meta.Provider})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// ---- pass-through ----

var passResponseHeaders = []string{"Content-Type", "Retry-After", "X-Request-Id", "Request-Id"}

// fwdOpts makes a pass-through attempt failover-friendly: with deferFail set a
// failure that happens before any byte reaches the client is returned as an
// *attemptFail instead of being written, so the caller can try another pool
// member. onOK is told when the answer was committed to the client.
type fwdOpts struct {
	deferFail bool
	onOK      func(latency time.Duration, tokens int)
	// stale, when > 0, bounds the time to the first meaningful output of a
	// streaming attempt (headers plus the first real event): past it the attempt
	// is aborted and reported as Outcome.Stale (silent provider failover).
	stale time.Duration
	// set per attempt by forwardOpt once the guard is armed
	deadline time.Time
	model    string
}

func (fo *fwdOpts) staleOn() bool { return fo != nil && fo.stale > 0 }

func (fo *fwdOpts) defers() bool { return fo != nil && fo.deferFail }

func (fo *fwdOpts) ok(start time.Time, tokens int) {
	if fo != nil && fo.onOK != nil {
		fo.onOK(time.Since(start), tokens)
	}
}

// attemptFail is a failed attempt that wrote nothing to the client yet.
type attemptFail struct {
	outcome pool.Outcome
	skip    bool // not the member's fault (it cannot serve this wire); try the next one
	msg     string // the provider's error text, when known (quota detection)
	replay  func(w http.ResponseWriter)
}

// forward sends body to the provider unchanged (key injected, default model
// filled in) and streams the answer back.
func forward(w http.ResponseWriter, r *http.Request, t *llmTarget, wireName, path string, body []byte) {
	forwardOpt(w, r, t, wireName, path, body, nil)
}

func forwardOpt(w http.ResponseWriter, r *http.Request, t *llmTarget, wireName, path string, body []byte, fo *fwdOpts) *attemptFail {
	start := time.Now()
	body = withDefaultModel(body, hubkeys.ModelOrDefault(t.meta))
	ctx := r.Context()
	var g *staleGuard
	if fo.staleOn() {
		ctx, g = newStaleGuard(ctx, fo.stale)
		defer g.release()
		fo.deadline, fo.model = g.deadline, bodyModel(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return failOrWrite(w, fo, pool.Outcome{Status: http.StatusBadGateway}, func(w http.ResponseWriter) {
			llmErr(w, wireName, http.StatusBadGateway, "upstream_unreachable", "could not build the provider request")
		})
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "synus-hub")
	if a := r.Header.Get("Accept"); a != "" {
		req.Header.Set("Accept", a)
	}
	if t.style == llm.StyleAnthropic {
		req.Header.Set("x-api-key", t.key)
		v := r.Header.Get("anthropic-version")
		if v == "" {
			v = "2023-06-01"
		}
		req.Header.Set("anthropic-version", v)
		if b := r.Header.Get("anthropic-beta"); b != "" {
			req.Header.Set("anthropic-beta", b)
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+t.key)
	}
	for k, v := range t.meta.ExtraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := llm.GuardedHTTPClient().Do(req)
	if err != nil {
		if r.Context().Err() != nil {
			return nil
		}
		if g != nil && g.fired.Load() {
			return staleFail(w, fo, wireName, fo.model, fo.stale)
		}
		return failOrWrite(w, fo, pool.Outcome{Failed: true}, func(w http.ResponseWriter) {
			llmErr(w, wireName, http.StatusBadGateway, "upstream_unreachable", "could not reach the model provider")
		})
	}
	defer resp.Body.Close()
	if g != nil && !g.disarm() {
		return staleFail(w, fo, wireName, fo.model, fo.stale)
	}
	hdr := http.Header{}
	for _, h := range passResponseHeaders {
		if v := resp.Header.Get(h); v != "" {
			hdr.Set(h, v)
		}
	}
	if resp.StatusCode >= 300 {
		// Errors are small; make sure the key can never be echoed back.
		eb, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		eb = bytes.ReplaceAll(eb, []byte(t.key), []byte("[redacted]"))
		eb = []byte(llm.ScrubKeys(string(eb)))
		status := resp.StatusCode
		out := pool.Outcome{Status: status, RetryAfter: llmRetryAfter(resp.Header.Get("Retry-After")), Quota: llm.IsQuotaError(status, string(eb))}
		f := failOrWrite(w, fo, out, func(w http.ResponseWriter) {
			for k, v := range hdr {
				w.Header()[k] = v
			}
			w.WriteHeader(status)
			_, _ = w.Write(eb)
		})
		if f != nil {
			f.msg = string(eb)
		}
		return f
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return forwardStreamOpt(w, r, resp, wireName, hdr, fo, start)
	}
	// A plain JSON answer: a 200 with nothing in it must not reach the node as
	// if it were a reply.
	data, _ := io.ReadAll(io.LimitReader(resp.Body, nonStreamCheckMax+1))
	if len(data) <= nonStreamCheckMax && jsonReplyEmpty(data) {
		return failOrWrite(w, fo, pool.Outcome{Kind: llm.KindEmpty}, func(w http.ResponseWriter) { emptyCompletion(w, wireName) })
	}
	for k, v := range hdr {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(data)
	if len(data) > nonStreamCheckMax {
		copyStream(w, resp.Body)
	}
	fo.ok(start, 0)
	return nil
}

// llmRetryAfter parses a Retry-After header in seconds (0 when absent or a date).
func llmRetryAfter(v string) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 0
}

// failOrWrite either writes the failure now (no failover) or hands it back.
func failOrWrite(w http.ResponseWriter, fo *fwdOpts, o pool.Outcome, write func(http.ResponseWriter)) *attemptFail {
	if fo.defers() {
		return &attemptFail{outcome: o, replay: write}
	}
	write(w)
	return nil
}

// Limits of the empty-completion check on pass-through responses.
const (
	holdMaxBytes      = 256 << 10 // stream bytes held while waiting for the first real event
	nonStreamCheckMax = 8 << 20   // largest JSON reply that is inspected
)

// holdMaxWait is how long a stream is held before it is passed through
// regardless (a slow reasoning model may stay quiet for a while). Tests shrink it.
var holdMaxWait = 15 * time.Second

// copyStream copies body to w, flushing as it goes.
func copyStream(w http.ResponseWriter, body io.Reader) {
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 16<<10)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// emptyCompletion answers 502 when the provider finished without producing
// any text, tool call, reasoning or error.
func emptyCompletion(w http.ResponseWriter, wireName string) {
	const msg = "the model provider returned an empty response (no text and no tool calls); retry, or pick another model"
	w.Header().Del("Retry-After")
	if wireName == wireAnthropic {
		writeJSON(w, http.StatusBadGateway, map[string]any{"type": "error", "error": map[string]string{"type": "empty_completion", "message": msg}})
		return
	}
	writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]string{"type": "empty_completion", "code": "empty_completion", "message": msg}})
}

// forwardStream passes an SSE answer through, but holds the first bytes
// (up to holdMaxBytes or holdMaxWait) until a meaningful event arrives, so a
// stream that ends with nothing can still become a 502 instead of an empty 200.
func forwardStream(w http.ResponseWriter, r *http.Request, resp *http.Response, wireName string) {
	forwardStreamOpt(w, r, resp, wireName, nil, nil, time.Now())
}

// forwardStreamOpt is forwardStream with failover support: with fo.deferFail an
// empty stream is returned as an attemptFail instead of a 502. hdr (may be nil)
// is copied to the response when the stream is committed.
func forwardStreamOpt(w http.ResponseWriter, r *http.Request, resp *http.Response, wireName string, hdr http.Header, fo *fwdOpts, start time.Time) *attemptFail {
	type piece struct {
		b   []byte
		err error
	}
	ch := make(chan piece, 8)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		buf := make([]byte, 16<<10)
		for {
			n, err := resp.Body.Read(buf)
			var p piece
			if n > 0 {
				p.b = append([]byte(nil), buf[:n]...)
			}
			p.err = err
			select {
			case ch <- p:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	var (
		held       bytes.Buffer
		pending    []byte
		meaningful bool
		eof        bool
	)
	wait, staleMode := holdMaxWait, fo.staleOn() && !fo.deadline.IsZero()
	if staleMode {
		// Until the attempt's deadline, not just the usual hold window: a stream
		// that stays silent past it is a stale provider, not a slow one.
		if wait = time.Until(fo.deadline); wait < 0 {
			wait = 0
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
hold:
	for !meaningful && !eof && held.Len() < holdMaxBytes {
		select {
		case p := <-ch:
			held.Write(p.b)
			pending = append(pending, p.b...)
			for {
				i := bytes.IndexByte(pending, '\n')
				if i < 0 {
					break
				}
				line := strings.TrimSpace(string(pending[:i]))
				pending = pending[i+1:]
				if d, ok := strings.CutPrefix(line, "data:"); ok && sseMeaningful(strings.TrimSpace(d)) {
					meaningful = true
				}
			}
			if p.err != nil {
				eof = true
			}
		case <-timer.C:
			if staleMode && !meaningful {
				return staleFail(w, fo, wireName, fo.model, fo.stale)
			}
			break hold
		case <-r.Context().Done():
			return nil
		}
	}
	if eof && !meaningful {
		if tail := strings.TrimSpace(string(pending)); tail != "" {
			if d, ok := strings.CutPrefix(tail, "data:"); ok && sseMeaningful(strings.TrimSpace(d)) {
				meaningful = true
			}
		}
		if !meaningful {
			return failOrWrite(w, fo, pool.Outcome{Kind: llm.KindEmpty}, func(w http.ResponseWriter) { emptyCompletion(w, wireName) })
		}
	}
	for k, v := range hdr {
		w.Header()[k] = v
	}
	fo.ok(start, 0)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(held.Bytes())
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	if eof {
		return nil
	}
	for {
		select {
		case p := <-ch:
			if len(p.b) > 0 {
				if _, werr := w.Write(p.b); werr != nil {
					return nil
				}
				if fl != nil {
					fl.Flush()
				}
			}
			if p.err != nil {
				return nil
			}
		case <-r.Context().Done():
			return nil
		}
	}
}

func nonEmptyJSON(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	switch s {
	case "", "null", `""`, "[]", "{}":
		return false
	}
	return true
}

// sseMeaningful reports whether one SSE data payload carries something the
// client can use: text, a tool call, reasoning, a refusal, or an error. It
// understands the OpenAI chat, OpenAI responses and Anthropic message streams.
func sseMeaningful(data string) bool {
	if data == "" || data == "[DONE]" {
		return false
	}
	var e struct {
		Type         string          `json:"type"`
		Error        json.RawMessage `json:"error"`
		Delta        json.RawMessage `json:"delta"`
		Item         json.RawMessage `json:"item"`
		ContentBlock struct {
			Type string `json:"type"`
		} `json:"content_block"`
		Choices []struct {
			Delta   map[string]json.RawMessage `json:"delta"`
			Message map[string]json.RawMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(data), &e); err != nil {
		return false
	}
	if nonEmptyJSON(e.Error) {
		return true
	}
	for _, c := range e.Choices {
		for _, m := range []map[string]json.RawMessage{c.Delta, c.Message} {
			for _, k := range []string{"content", "tool_calls", "function_call", "reasoning_content", "reasoning", "reasoning_details", "refusal"} {
				if nonEmptyJSON(m[k]) {
					return true
				}
			}
		}
	}
	switch {
	case e.Type == "error" || e.Type == "response.failed":
		return true
	case e.Type == "content_block_start":
		return e.ContentBlock.Type == "tool_use" || e.ContentBlock.Type == "server_tool_use"
	case e.Type == "content_block_delta":
		var raw map[string]json.RawMessage
		if json.Unmarshal(e.Delta, &raw) == nil {
			for _, k := range []string{"text", "thinking", "partial_json"} {
				if nonEmptyJSON(raw[k]) {
					return true
				}
			}
		}
	case strings.HasPrefix(e.Type, "response.") && strings.HasSuffix(e.Type, ".delta"):
		// output_text, refusal, reasoning_*, function_call_arguments
		return nonEmptyJSON(e.Delta)
	case e.Type == "response.output_item.added":
		var it struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(e.Item, &it)
		return it.Type == "function_call"
	}
	return false
}

// jsonReplyEmpty reports whether a successful non-streaming reply is
// well-formed but has no text and no tool calls. Bodies in an unknown shape
// are never judged empty.
func jsonReplyEmpty(data []byte) bool {
	var top struct {
		Choices []struct {
			Message map[string]json.RawMessage `json:"message"`
		} `json:"choices"`
		Content json.RawMessage   `json:"content"`
		Output  []json.RawMessage `json:"output"`
		Error   json.RawMessage   `json:"error"`
	}
	if json.Unmarshal(data, &top) != nil || nonEmptyJSON(top.Error) {
		return false
	}
	switch {
	case top.Choices != nil:
		if len(top.Choices) == 0 {
			return true
		}
		m := top.Choices[0].Message
		if strings.TrimSpace(llm.LenientText(m["content"])) != "" {
			return false
		}
		for _, k := range []string{"tool_calls", "function_call", "refusal"} {
			if nonEmptyJSON(m[k]) {
				return false
			}
		}
		return true
	case top.Content != nil:
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(top.Content, &blocks) != nil {
			return false
		}
		for _, b := range blocks {
			if b.Type == "tool_use" || b.Type == "server_tool_use" || strings.TrimSpace(b.Text) != "" {
				return false
			}
		}
		return true
	case top.Output != nil:
		for _, raw := range top.Output {
			var o struct {
				Type    string          `json:"type"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(raw, &o) != nil {
				return false
			}
			if o.Type == "function_call" {
				return false
			}
			var parts []struct {
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			}
			if json.Unmarshal(o.Content, &parts) == nil {
				for _, p := range parts {
					if strings.TrimSpace(p.Text) != "" || strings.TrimSpace(p.Refusal) != "" {
						return false
					}
				}
			}
		}
		return true
	}
	return false
}

// withDefaultModel fills "model" when the request left it out.
func withDefaultModel(body []byte, def string) []byte {
	if def == "" {
		return body
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return body
	}
	if raw, ok := m["model"]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			return body
		}
	}
	m["model"], _ = json.Marshal(def)
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

// ---- chat/completions ----

func (s *server) handleNodeLLMChat(w0 http.ResponseWriter, r *http.Request) {
	w, done, ok := s.llmBegin(w0, r, wireOpenAI)
	if !ok {
		return
	}
	defer done()
	body, ok := readLLMBody(w, r, wireOpenAI)
	if !ok {
		return
	}
	t, route, ok := s.resolveLLMBody(w, r, wireOpenAI, body)
	if !ok {
		return
	}
	if route != nil {
		s.servePool(w, r, wireOpenAI, epChat, body, route)
		return
	}
	noteModel(w, body, t.meta)
	s.serveTarget(w, r, wireOpenAI, epChat, body, t)
}

// serveChat answers POST chat/completions on target t (fo nil: no failover).
func serveChat(w http.ResponseWriter, r *http.Request, t *llmTarget, body []byte, fo *fwdOpts) *attemptFail {
	if t.style == llm.StyleOpenAIChat {
		return forwardOpt(w, r, t, wireOpenAI, "/chat/completions", body, fo)
	}
	req, stream, includeUsage, err := parseChatRequest(body, t.meta)
	if err != nil {
		llmErr(w, wireOpenAI, http.StatusBadRequest, "invalid_request", err.Error())
		return nil
	}
	c, err := hubkeys.NewClient(t.meta, t.key)
	if err != nil {
		llmErr(w, wireOpenAI, http.StatusBadRequest, "invalid_key_config", err.Error())
		return nil
	}
	return runTranslatedOpt(w, r, c, req, stream, &chatOut{model: req.Model, includeUsage: includeUsage}, fo)
}

func (s *server) handleNodeLLMResponses(w0 http.ResponseWriter, r *http.Request) {
	w, done, ok := s.llmBegin(w0, r, wireOpenAI)
	if !ok {
		return
	}
	defer done()
	body, ok := readLLMBody(w, r, wireOpenAI)
	if !ok {
		return
	}
	t, route, ok := s.resolveLLMBody(w, r, wireOpenAI, body)
	if !ok {
		return
	}
	if route != nil {
		s.servePool(w, r, wireOpenAI, epResponses, body, route)
		return
	}
	noteModel(w, body, t.meta)
	s.serveTarget(w, r, wireOpenAI, epResponses, body, t)
}

// serveResponses answers POST responses on target t.
func serveResponses(w http.ResponseWriter, r *http.Request, t *llmTarget, body []byte, fo *fwdOpts) *attemptFail {
	prov := strings.ToLower(strings.TrimSpace(t.meta.Provider))
	if t.style == llm.StyleOpenAIResponses || (prov == "openai" && t.style == llm.StyleOpenAIChat) {
		return forwardOpt(w, r, t, wireOpenAI, "/responses", body, fo)
	}
	const msg = "this key's provider does not offer the OpenAI responses API; use chat/completions or the Anthropic messages endpoint"
	if fo.defers() {
		return &attemptFail{skip: true, replay: func(w http.ResponseWriter) {
			llmErr(w, wireOpenAI, http.StatusBadRequest, "unsupported_wire", msg)
		}}
	}
	llmErr(w, wireOpenAI, http.StatusBadRequest, "unsupported_wire", msg)
	return nil
}

func (s *server) handleNodeLLMMessages(w0 http.ResponseWriter, r *http.Request) {
	w, done, ok := s.llmBegin(w0, r, wireAnthropic)
	if !ok {
		return
	}
	defer done()
	body, ok := readLLMBody(w, r, wireAnthropic)
	if !ok {
		return
	}
	t, route, ok := s.resolveLLMBody(w, r, wireAnthropic, body)
	if !ok {
		return
	}
	if route != nil {
		s.servePool(w, r, wireAnthropic, epMessages, body, route)
		return
	}
	noteModel(w, body, t.meta)
	s.serveTarget(w, r, wireAnthropic, epMessages, body, t)
}

// serveMessages answers POST anthropic messages on target t.
func serveMessages(w http.ResponseWriter, r *http.Request, t *llmTarget, body []byte, fo *fwdOpts) *attemptFail {
	if t.style == llm.StyleAnthropic {
		return forwardOpt(w, r, t, wireAnthropic, "/messages", body, fo)
	}
	req, stream, err := parseAnthropicRequest(body, t.meta)
	if err != nil {
		llmErr(w, wireAnthropic, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil
	}
	c, err := hubkeys.NewClient(t.meta, t.key)
	if err != nil {
		llmErr(w, wireAnthropic, http.StatusBadRequest, "invalid_key_config", err.Error())
		return nil
	}
	return runTranslatedOpt(w, r, c, req, stream, &anthropicOut{model: req.Model}, fo)
}

// ---- translation engine ----

// emitter renders a normalised model reply in one wire format.
type emitter interface {
	wire() string
	// begin writes stream preamble; text writes one text delta (after begin).
	begin(sw *sseWriter)
	text(sw *sseWriter, s string)
	// end closes a stream with the final message.
	end(sw *sseWriter, m llm.Message, u llm.Usage)
	// midError reports a failure after the stream started.
	midError(sw *sseWriter, msg string)
	// body renders the whole reply for a non-stream request.
	body(m llm.Message, u llm.Usage) any
}

type sseWriter struct {
	w       http.ResponseWriter
	fl      http.Flusher
	started bool
}

func (sw *sseWriter) start() {
	if sw.started {
		return
	}
	sw.started = true
	h := sw.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	sw.w.WriteHeader(http.StatusOK)
}

// event writes one SSE message; name "" omits the event line.
func (sw *sseWriter) event(name string, v any) {
	sw.start()
	var b bytes.Buffer
	if name != "" {
		b.WriteString("event: " + name + "\n")
	}
	b.WriteString("data: ")
	if s, ok := v.(string); ok {
		b.WriteString(s)
	} else {
		j, _ := json.Marshal(v)
		b.Write(j)
	}
	b.WriteString("\n\n")
	_, _ = sw.w.Write(b.Bytes())
	if sw.fl != nil {
		sw.fl.Flush()
	}
}

func runTranslated(w http.ResponseWriter, r *http.Request, c llm.Client, req llm.Request, stream bool, em emitter) {
	runTranslatedOpt(w, r, c, req, stream, em, nil)
}

// runTranslatedOpt is runTranslated with failover support: with fo.deferFail an
// error before any output reached the client is returned as an *attemptFail.
func runTranslatedOpt(w http.ResponseWriter, r *http.Request, c llm.Client, req llm.Request, stream bool, em emitter, fo *fwdOpts) *attemptFail {
	start := time.Now()
	fail := func(err error) *attemptFail {
		o := pool.OutcomeOf(err, 0, llm.Usage{})
		f := failOrWrite(w, fo, o, func(w http.ResponseWriter) { upstreamErr(w, r, em.wire(), err) })
		if f != nil {
			f.msg = err.Error()
		}
		return f
	}
	if !stream {
		msg, usage, err := c.Stream(r.Context(), req, func(llm.Delta) error { return nil })
		if err != nil {
			if r.Context().Err() != nil {
				return nil
			}
			return fail(err)
		}
		writeJSON(w, http.StatusOK, em.body(msg, usage))
		noteTokens(w, usage)
		fo.ok(start, usage.InputTokens+usage.OutputTokens)
		return nil
	}
	sw := &sseWriter{w: w}
	sw.fl, _ = w.(http.Flusher)
	began := false
	ctx := r.Context()
	var g *staleGuard
	if fo.staleOn() {
		ctx, g = newStaleGuard(ctx, fo.stale)
		defer g.release()
	}
	msg, usage, err := c.Stream(ctx, req, func(d llm.Delta) error {
		if g != nil {
			g.disarm() // the provider produced output
		}
		if d.Text == "" {
			return nil
		}
		if !began {
			began = true
			em.begin(sw)
		}
		em.text(sw, d.Text)
		return nil
	})
	if err != nil {
		if r.Context().Err() != nil {
			return nil
		}
		if g != nil && g.fired.Load() && !sw.started {
			return staleFail(w, fo, em.wire(), req.Model, fo.stale)
		}
		if !sw.started {
			return fail(err)
		}
		em.midError(sw, publicLLMError(err))
		return nil
	}
	if !began {
		em.begin(sw)
	}
	em.end(sw, msg, usage)
	noteTokens(w, usage)
	fo.ok(start, usage.InputTokens+usage.OutputTokens)
	return nil
}

func publicLLMError(err error) string {
	var le *llm.Error
	if errors.As(err, &le) && le.Message != "" {
		return le.Message
	}
	return "the model provider failed"
}

func upstreamErr(w http.ResponseWriter, r *http.Request, wireName string, err error) {
	if r.Context().Err() != nil {
		return
	}
	if k := llm.KindOf(err); k == llm.KindEmpty || k == llm.KindTruncatedReasoning {
		emptyCompletion(w, wireName)
		return
	}
	status := http.StatusBadGateway
	var le *llm.Error
	if errors.As(err, &le) && le.Status >= 400 && le.Status < 600 {
		status = le.Status
	}
	llmErr(w, wireName, status, "upstream_error", publicLLMError(err))
}

func newLLMID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func parseDataURL(u string) (mime string, data []byte, ok bool) {
	rest, found := strings.CutPrefix(u, "data:")
	if !found {
		return "", nil, false
	}
	head, payload, found := strings.Cut(rest, ",")
	if !found || !strings.HasSuffix(head, ";base64") {
		return "", nil, false
	}
	d, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", nil, false
	}
	return strings.TrimSuffix(head, ";base64"), d, true
}

func stopReasonOf(m llm.Message) string {
	if len(m.ToolCalls) > 0 {
		return llm.StopToolCalls
	}
	if m.StopReason == "" {
		return llm.StopEnd
	}
	return m.StopReason
}

// ---- OpenAI chat request / output ----

type oaToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []oaToolCall    `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
	Name       string          `json:"name"`
}

func parseChatRequest(body []byte, meta hubkeys.Meta) (req llm.Request, stream, includeUsage bool, err error) {
	var in struct {
		Model               string          `json:"model"`
		Messages            []oaMessage     `json:"messages"`
		Tools               json.RawMessage `json:"tools"`
		MaxTokens           int             `json:"max_tokens"`
		MaxCompletionTokens int             `json:"max_completion_tokens"`
		Temperature         *float64        `json:"temperature"`
		Stream              bool            `json:"stream"`
		StreamOptions       struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err = json.Unmarshal(body, &in); err != nil {
		return req, false, false, errors.New("request body is not valid JSON")
	}
	if len(in.Messages) == 0 {
		return req, false, false, errors.New("messages is required")
	}
	req.Model = in.Model
	if req.Model == "" {
		req.Model = hubkeys.ModelOrDefault(meta)
	}
	req.Temperature = in.Temperature
	req.MaxTokens = in.MaxCompletionTokens
	if req.MaxTokens == 0 {
		req.MaxTokens = in.MaxTokens
	}
	for _, m := range in.Messages {
		role := m.Role
		if role == "developer" {
			role = "system"
		}
		switch role {
		case "system", "user", "assistant", "tool":
		default:
			continue
		}
		text, parts := oaContent(m.Content)
		msg := llm.Message{Role: role, Content: text, ToolCallID: m.ToolCallID, Name: m.Name}
		if role == "user" && len(parts) > 0 {
			msg.Parts = parts
		}
		for _, tc := range m.ToolCalls {
			args := json.RawMessage(tc.Function.Arguments)
			if !json.Valid(args) || len(bytes.TrimSpace(args)) == 0 || bytes.TrimSpace(args)[0] != '{' {
				args = json.RawMessage("{}")
			}
			msg.ToolCalls = append(msg.ToolCalls, llm.ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: args})
		}
		req.Messages = append(req.Messages, msg)
	}
	var tools []struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}
	if len(in.Tools) > 0 && json.Unmarshal(in.Tools, &tools) == nil {
		for _, t := range tools {
			if t.Function.Name == "" {
				continue
			}
			req.Tools = append(req.Tools, llm.Tool{Name: t.Function.Name, Description: t.Function.Description, Parameters: t.Function.Parameters})
		}
	}
	return req, in.Stream, in.StreamOptions.IncludeUsage, nil
}

// oaContent flattens a chat message content (string, null or parts). parts is
// only non-nil when the message carries images.
func oaContent(raw json.RawMessage) (string, []llm.Part) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var arr []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if json.Unmarshal(raw, &arr) != nil {
		return "", nil
	}
	var text strings.Builder
	var parts []llm.Part
	hasImg := false
	for _, p := range arr {
		switch p.Type {
		case "text", "input_text":
			text.WriteString(p.Text)
			parts = append(parts, llm.TextPart(p.Text))
		case "image_url":
			if mime, data, ok := parseDataURL(p.ImageURL.URL); ok {
				parts = append(parts, llm.ImagePart(mime, data))
				hasImg = true
			} else {
				text.WriteString("[image: " + p.ImageURL.URL + "]")
				parts = append(parts, llm.TextPart("[image: "+p.ImageURL.URL+"]"))
			}
		}
	}
	if !hasImg {
		return text.String(), nil
	}
	return text.String(), parts
}

type chatOut struct {
	model        string
	includeUsage bool
	id           string
	created      int64
}

func (c *chatOut) wire() string { return wireOpenAI }

func (c *chatOut) init() {
	if c.id == "" {
		c.id = newLLMID("chatcmpl-")
		c.created = time.Now().Unix()
	}
}

func (c *chatOut) chunk(delta map[string]any, finish any) map[string]any {
	c.init()
	return map[string]any{"id": c.id, "object": "chat.completion.chunk", "created": c.created, "model": c.model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
}

func (c *chatOut) begin(sw *sseWriter) {
	sw.event("", c.chunk(map[string]any{"role": "assistant", "content": ""}, nil))
}

func (c *chatOut) text(sw *sseWriter, s string) {
	sw.event("", c.chunk(map[string]any{"content": s}, nil))
}

func oaToolCalls(calls []llm.ToolCall, withIndex bool) []any {
	out := make([]any, 0, len(calls))
	for i, tc := range calls {
		args := string(tc.Arguments)
		if args == "" {
			args = "{}"
		}
		e := map[string]any{"id": tc.ID, "type": "function", "function": map[string]any{"name": tc.Name, "arguments": args}}
		if withIndex {
			e["index"] = i
		}
		out = append(out, e)
	}
	return out
}

func finishOf(m llm.Message) string {
	switch stopReasonOf(m) {
	case llm.StopToolCalls:
		return "tool_calls"
	case llm.StopLength:
		return "length"
	}
	return "stop"
}

func (c *chatOut) end(sw *sseWriter, m llm.Message, u llm.Usage) {
	if len(m.ToolCalls) > 0 {
		sw.event("", c.chunk(map[string]any{"tool_calls": oaToolCalls(m.ToolCalls, true)}, nil))
	}
	sw.event("", c.chunk(map[string]any{}, finishOf(m)))
	if c.includeUsage {
		c.init()
		sw.event("", map[string]any{"id": c.id, "object": "chat.completion.chunk", "created": c.created, "model": c.model,
			"choices": []any{}, "usage": oaUsage(u)})
	}
	sw.event("", "[DONE]")
}

func oaUsage(u llm.Usage) map[string]int {
	return map[string]int{"prompt_tokens": u.InputTokens, "completion_tokens": u.OutputTokens, "total_tokens": u.InputTokens + u.OutputTokens}
}

func (c *chatOut) midError(sw *sseWriter, msg string) {
	sw.event("", map[string]any{"error": map[string]string{"message": msg, "type": "synus_error", "code": "upstream_error"}})
	sw.event("", "[DONE]")
}

func (c *chatOut) body(m llm.Message, u llm.Usage) any {
	c.init()
	msg := map[string]any{"role": "assistant", "content": m.Content}
	if len(m.ToolCalls) > 0 {
		msg["tool_calls"] = oaToolCalls(m.ToolCalls, false)
		if m.Content == "" {
			msg["content"] = nil
		}
	}
	return map[string]any{"id": c.id, "object": "chat.completion", "created": c.created, "model": c.model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finishOf(m)}}, "usage": oaUsage(u)}
}

// ---- Anthropic messages request / output ----

type anBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
	Source    struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	} `json:"source"`
}

func anBlocks(raw json.RawMessage) []anBlock {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []anBlock{{Type: "text", Text: s}}
	}
	var bl []anBlock
	_ = json.Unmarshal(raw, &bl)
	return bl
}

func anText(raw json.RawMessage) string {
	var sb strings.Builder
	for _, b := range anBlocks(raw) {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func parseAnthropicRequest(body []byte, meta hubkeys.Meta) (req llm.Request, stream bool, err error) {
	var in struct {
		Model    string          `json:"model"`
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
		MaxTokens   int      `json:"max_tokens"`
		Temperature *float64 `json:"temperature"`
		Stream      bool     `json:"stream"`
	}
	if err = json.Unmarshal(body, &in); err != nil {
		return req, false, errors.New("request body is not valid JSON")
	}
	if len(in.Messages) == 0 {
		return req, false, errors.New("messages is required")
	}
	req.Model = in.Model
	if req.Model == "" {
		req.Model = hubkeys.ModelOrDefault(meta)
	}
	req.MaxTokens, req.Temperature = in.MaxTokens, in.Temperature
	if sys := anText(in.System); sys != "" {
		req.Messages = append(req.Messages, llm.Message{Role: "system", Content: sys})
	}
	for _, m := range in.Messages {
		blocks := anBlocks(m.Content)
		switch m.Role {
		case "assistant":
			msg := llm.Message{Role: "assistant"}
			for _, b := range blocks {
				switch b.Type {
				case "text":
					msg.Content += b.Text
				case "tool_use":
					args := b.Input
					if len(bytes.TrimSpace(args)) == 0 || !json.Valid(args) {
						args = json.RawMessage("{}")
					}
					msg.ToolCalls = append(msg.ToolCalls, llm.ToolCall{ID: b.ID, Name: b.Name, Arguments: args})
				}
			}
			req.Messages = append(req.Messages, msg)
		case "user":
			var text strings.Builder
			var parts []llm.Part
			hasImg := false
			for _, b := range blocks {
				switch b.Type {
				case "tool_result":
					txt := anText(b.Content)
					if b.IsError && txt != "" {
						txt = "Error: " + txt
					}
					req.Messages = append(req.Messages, llm.Message{Role: "tool", ToolCallID: b.ToolUseID, Content: txt})
				case "text":
					text.WriteString(b.Text)
					parts = append(parts, llm.TextPart(b.Text))
				case "image":
					if b.Source.Type == "base64" {
						if d, derr := base64.StdEncoding.DecodeString(b.Source.Data); derr == nil {
							parts = append(parts, llm.ImagePart(b.Source.MediaType, d))
							hasImg = true
						}
					}
				}
			}
			if text.Len() == 0 && !hasImg {
				continue
			}
			msg := llm.Message{Role: "user", Content: text.String()}
			if hasImg {
				msg.Parts = parts
			}
			req.Messages = append(req.Messages, msg)
		}
	}
	for _, t := range in.Tools {
		if t.Name == "" || len(t.InputSchema) == 0 {
			continue
		}
		req.Tools = append(req.Tools, llm.Tool{Name: t.Name, Description: t.Description, Parameters: t.InputSchema})
	}
	return req, in.Stream, nil
}

type anthropicOut struct {
	model     string
	id        string
	textOpen  bool
	nextIndex int
}

func (a *anthropicOut) wire() string { return wireAnthropic }

func (a *anthropicOut) begin(sw *sseWriter) {
	a.id = newLLMID("msg_")
	sw.event("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": a.id, "type": "message", "role": "assistant", "model": a.model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 0, "output_tokens": 0}}})
}

func (a *anthropicOut) text(sw *sseWriter, s string) {
	if !a.textOpen {
		a.textOpen = true
		sw.event("content_block_start", map[string]any{"type": "content_block_start", "index": a.nextIndex,
			"content_block": map[string]any{"type": "text", "text": ""}})
	}
	sw.event("content_block_delta", map[string]any{"type": "content_block_delta", "index": a.nextIndex,
		"delta": map[string]any{"type": "text_delta", "text": s}})
}

func (a *anthropicOut) closeText(sw *sseWriter) {
	if a.textOpen {
		sw.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": a.nextIndex})
		a.textOpen = false
		a.nextIndex++
	}
}

func anStop(m llm.Message) string {
	switch stopReasonOf(m) {
	case llm.StopToolCalls:
		return "tool_use"
	case llm.StopLength:
		return "max_tokens"
	}
	return "end_turn"
}

func (a *anthropicOut) end(sw *sseWriter, m llm.Message, u llm.Usage) {
	a.closeText(sw)
	for _, tc := range m.ToolCalls {
		args := string(tc.Arguments)
		if args == "" {
			args = "{}"
		}
		sw.event("content_block_start", map[string]any{"type": "content_block_start", "index": a.nextIndex,
			"content_block": map[string]any{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": map[string]any{}}})
		sw.event("content_block_delta", map[string]any{"type": "content_block_delta", "index": a.nextIndex,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": args}})
		sw.event("content_block_stop", map[string]any{"type": "content_block_stop", "index": a.nextIndex})
		a.nextIndex++
	}
	sw.event("message_delta", map[string]any{"type": "message_delta",
		"delta": map[string]any{"stop_reason": anStop(m), "stop_sequence": nil},
		"usage": map[string]int{"input_tokens": u.InputTokens, "output_tokens": u.OutputTokens}})
	sw.event("message_stop", map[string]any{"type": "message_stop"})
}

func (a *anthropicOut) midError(sw *sseWriter, msg string) {
	sw.event("error", map[string]any{"type": "error", "error": map[string]string{"type": "api_error", "message": msg}})
}

func (a *anthropicOut) body(m llm.Message, u llm.Usage) any {
	content := []any{}
	if m.Content != "" {
		content = append(content, map[string]any{"type": "text", "text": m.Content})
	}
	for _, tc := range m.ToolCalls {
		in := tc.Arguments
		if len(in) == 0 {
			in = json.RawMessage("{}")
		}
		content = append(content, map[string]any{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": in})
	}
	return map[string]any{"id": newLLMID("msg_"), "type": "message", "role": "assistant", "model": a.model,
		"content": content, "stop_reason": anStop(m), "stop_sequence": nil,
		"usage": map[string]int{"input_tokens": u.InputTokens, "output_tokens": u.OutputTokens}}
}

// recoveryAllowed is orch.RecoverAllowed: an automatic recovery turn starts
// only for a user who is not suspended and still has hub-LLM budget today
// (read-only peek at the counter that spendLLMBudgetBot charges).
func (s *server) recoveryAllowed(ctx context.Context, userID string) bool {
	if s.acct != nil {
		if fl, err := s.acct.UserFlags(ctx, userID); err != nil || fl.Suspended {
			return false
		}
	}
	bu, ok := any(s.deps.Store).(contracts.BotUsageStore)
	if !ok || bu == nil {
		return true
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	n, err := bu.AddBotLLMUsage(dctx, userID, "", time.Now().UTC().Format("2006-01-02"), 0, 0, 0)
	return err != nil || n < int64(nodeLLMBudgetFn())
}
