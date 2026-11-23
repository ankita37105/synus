package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Per-task scoped hub-LLM tokens.
//
// A legacy "snl_<hash>.<sig>" token is the node's LLM credential: valid for any
// run on the node and, historically, for any hub key of the owner. A scoped
// token "snl_s.<claims>.<sig>" is minted by the hub for ONE run (orch passes it
// in the run frame; the link makes it the hub-proxy API key of that run only):
//
//	claims = {u: user, t: task, n: node, s: secret id | p: pool id, e: expiry}
//
// It is signed with the same HMAC key family as the legacy token (derived from
// the hub token secret, different label) and is only honoured while the task
// is running or waiting on that node. The proxy rejects any secret id or pool
// outside the claims.
//
// Compatibility (one release): legacy tokens still work, but are limited to
// the keys the node can legitimately be using: the owner's default hub key,
// and the keys / pools of tasks that ran on this node. SYNUS_NODE_LLM_LEGACY_OPEN=1
// restores the old owner-wide access. The legacy path and the switch go away
// once every link issues scoped tokens.

const scopedTokenPrefix = llmTokenPrefix + "s."

// scopedTokenTTL bounds a scoped token; runs longer than this need a new task.
const scopedTokenTTL = 24 * time.Hour

const maxScopedTokenLen = 1024

type llmClaims struct {
	User   string `json:"u"`
	Task   string `json:"t"`
	Node   string `json:"n"`
	Secret string `json:"s,omitempty"`
	Pool   string `json:"p,omitempty"`
	// Auto: the run is on the Auto model, so the proxy may fail over to the
	// owner's other hub keys (never chosen by the caller; see serveTarget).
	Auto bool  `json:"a,omitempty"`
	Exp  int64 `json:"e"`
}

func (s *server) scopedSig(payload string) string {
	m := hmac.New(sha256.New, s.llmTokenKey())
	m.Write([]byte("scoped/v1."))
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// mintScopedLLMToken signs claims for one run.
func (s *server) mintScopedLLMToken(c llmClaims) string {
	raw, _ := json.Marshal(c)
	p := base64.RawURLEncoding.EncodeToString(raw)
	return scopedTokenPrefix + p + "." + s.scopedSig(p)
}

// parseScopedLLMToken verifies the signature and expiry. ok is false for
// anything that is not a valid, unexpired scoped token.
func (s *server) parseScopedLLMToken(tok string, now time.Time) (llmClaims, bool) {
	rest, isScoped := strings.CutPrefix(tok, scopedTokenPrefix)
	if !isScoped {
		return llmClaims{}, false
	}
	p, sig, ok := strings.Cut(rest, ".")
	if !ok || subtle.ConstantTimeCompare([]byte(sig), []byte(s.scopedSig(p))) != 1 {
		return llmClaims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return llmClaims{}, false
	}
	var c llmClaims
	if json.Unmarshal(raw, &c) != nil || c.User == "" || c.Task == "" || c.Node == "" || c.Exp < now.Unix() {
		return llmClaims{}, false
	}
	if (c.Secret == "") == (c.Pool == "") {
		return llmClaims{}, false // exactly one of secret / pool
	}
	return c, true
}

type claimsCtxKey struct{}

func claimsFrom(r *http.Request) (llmClaims, bool) {
	c, ok := r.Context().Value(claimsCtxKey{}).(llmClaims)
	return c, ok
}

// llmLegacyOpen reports the compatibility switch (see the comment above).
var llmLegacyOpen = func() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("SYNUS_NODE_LLM_LEGACY_OPEN")))
	return v == "1" || v == "true" || v == "yes"
}

const (
	// postFinishWindow / postFinishMaxCalls bound the grace period in which a
	// finished (done) task may still make a few model calls: the agent's
	// auxiliary title generation runs right after the task ends.
	postFinishWindow   = 2 * time.Minute
	postFinishMaxCalls = 4
)

// postFinishCalls counts model calls per task after it finished. Entries expire
// with the grace window and are swept on use, so the map cannot grow unbounded.
type postFinishCalls struct {
	mu    sync.Mutex
	m     map[string]postFinishEntry
	limit int // calls per task; 0 = postFinishMaxCalls
}

type postFinishEntry struct {
	n      int
	expiry time.Time
}

// take consumes one post-finish call for the task; false when the budget is spent.
func (p *postFinishCalls) take(id string, expiry, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]postFinishEntry{}
	}
	for k, e := range p.m {
		if !now.Before(e.expiry) {
			delete(p.m, k)
		}
	}
	e := p.m[id]
	limit := p.limit
	if limit <= 0 {
		limit = postFinishMaxCalls
	}
	if e.n >= limit {
		return false
	}
	e.n++
	e.expiry = expiry
	p.m[id] = e
	return true
}

// taskAllowsLLM reports whether a task may make hub-LLM calls: always while
// running or waiting; for a task that finished "done" (not failed/stopped) only
// within postFinishWindow of finishing and for at most postFinishMaxCalls calls.
func (s *server) taskAllowsLLM(t contracts.Task, now time.Time) bool {
	switch t.Status {
	case contracts.TaskRunning, contracts.TaskWaiting:
		return true
	case contracts.TaskDone:
		if t.FinishedAt.IsZero() {
			return false
		}
		expiry := t.FinishedAt.Add(postFinishWindow)
		if !now.Before(expiry) {
			return false
		}
		return s.postFinish.take(t.ID, expiry, now)
	}
	return false
}

// authScopedLLM authenticates a scoped token: signature, expiry, and that the
// task is live on the claimed node. It returns the node.
func (s *server) authScopedLLM(r *http.Request, tok string) (contracts.Node, llmClaims, int, string) {
	c, ok := s.parseScopedLLMToken(tok, time.Now())
	if !ok {
		return contracts.Node{}, c, http.StatusUnauthorized, "invalid model token"
	}
	t, err := s.deps.Store.GetTask(r.Context(), c.User, c.Task)
	if err != nil || t.NodeID != c.Node || t.UserID != c.User {
		return contracts.Node{}, c, http.StatusUnauthorized, "invalid model token"
	}
	if !s.taskAllowsLLM(t, time.Now()) {
		return contracts.Node{}, c, http.StatusForbidden, "that task is not running"
	}
	n, err := s.deps.Store.GetNode(r.Context(), c.User, c.Node)
	if err != nil {
		return contracts.Node{}, c, http.StatusUnauthorized, "invalid model token"
	}
	return n, c, 0, ""
}
