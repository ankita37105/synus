package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm/pool"
)

// Hub LLM proxy: pool aliases and per-task scoping.
//
// A request whose "model" is one of the owner's pool aliases is served by the
// pool: the proxy picks a member (strategy, cooldowns, rate limits), rewrites
// the key, endpoint and model, and fails over to another member as long as no
// byte has reached the node yet. Outcomes feed the same Health the cloud agent
// uses. See llm_scope.go for the token scoping rules.

type llmEndpoint int

const (
	epChat llmEndpoint = iota
	epResponses
	epMessages
)

type poolRoute struct {
	cp   contracts.Pool
	pool *pool.Pool
}

// bodyModel reads "model" from a JSON request body ("" when absent or invalid).
func bodyModel(body []byte) string {
	var in struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &in)
	return strings.TrimSpace(in.Model)
}

// setBodyModel returns body with "model" replaced.
func setBodyModel(body []byte, model string) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return body
	}
	m["model"], _ = json.Marshal(model)
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

// activeNodeTasks returns the tasks of the node's owner that ran on this node.
func (s *server) nodeTasks(ctx context.Context, node contracts.Node) []contracts.Task {
	ts, err := s.deps.Store.ListTasks(ctx, node.UserID, "")
	if err != nil {
		return nil
	}
	var out []contracts.Task
	for _, t := range ts {
		if t.NodeID == node.ID {
			out = append(out, t)
		}
	}
	return out
}

// poolMemberIDs lists the secret ids of a user's pool (all members, any storage).
func (s *server) poolMemberIDs(ctx context.Context, userID, poolID string) []string {
	ps := s.poolStore()
	if ps == nil || poolID == "" {
		return nil
	}
	cp, err := ps.GetPool(ctx, userID, poolID)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(cp.Members))
	for _, m := range cp.Members {
		ids = append(ids, m.SecretID)
	}
	return ids
}

// firstPoolSecret is the first hub-stored member of the pool (the secret a
// pool-scoped call without an explicit key header is attributed to).
func (s *server) firstPoolSecret(ctx context.Context, userID, poolID string) string {
	ps := s.poolStore()
	if ps == nil || poolID == "" {
		return ""
	}
	cp, err := ps.GetPool(ctx, userID, poolID)
	if err != nil {
		return ""
	}
	if hm := s.hubMembers(ctx, userID, cp); len(hm) > 0 {
		return hm[0].SecretID
	}
	return ""
}

// legacyAllowed is what an unscoped (legacy) node token may use: the owner's
// default hub key, and the keys and pools of tasks currently running or
// waiting on this node (not finished ones).
func (s *server) legacyAllowed(ctx context.Context, node contracts.Node) (secrets, pools map[string]bool) {
	secrets, pools = map[string]bool{}, map[string]bool{}
	if id, ok, err := s.deps.HubKeys.Default(ctx, node.UserID); err == nil && ok {
		secrets[id] = true
	}
	for _, t := range s.nodeTasks(ctx, node) {
		// Only live runs: a finished task's keys are no longer reachable by
		// the (never-expiring) legacy token.
		if t.Status != contracts.TaskRunning && t.Status != contracts.TaskWaiting {
			continue
		}
		if t.ModelSecretID != "" {
			secrets[t.ModelSecretID] = true
		}
		if cp, ok := s.poolByAlias(ctx, node.UserID, t.Model); ok {
			pools[cp.ID] = true
			for _, m := range cp.Members {
				secrets[m.SecretID] = true
			}
		}
	}
	return secrets, pools
}

// secretInScope reports whether the caller may use secretID, answering 403
// secret_not_allowed otherwise.
func (s *server) secretInScope(w http.ResponseWriter, r *http.Request, wireName string, node contracts.Node, secretID string) bool {
	ctx := r.Context()
	if cl, ok := claimsFrom(r); ok {
		allowed := cl.Secret == secretID
		if !allowed && cl.Pool != "" {
			for _, id := range s.poolMemberIDs(ctx, node.UserID, cl.Pool) {
				if id == secretID {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			llmErr(w, wireName, http.StatusForbidden, "secret_not_allowed", "this model token cannot use that key")
		}
		return allowed
	}
	if llmLegacyOpen() {
		return true
	}
	secrets, _ := s.legacyAllowed(ctx, node)
	if !secrets[secretID] {
		llmErr(w, wireName, http.StatusForbidden, "secret_not_allowed", "this server's model token cannot use that key; update the server so runs get a per-task token")
		return false
	}
	return true
}

// poolInScope reports whether the caller may use pool cp.
func (s *server) poolInScope(r *http.Request, node contracts.Node, cp contracts.Pool) bool {
	if cl, ok := claimsFrom(r); ok {
		return cl.Pool == cp.ID
	}
	if llmLegacyOpen() {
		return true
	}
	_, pools := s.legacyAllowed(r.Context(), node)
	return pools[cp.ID]
}

// resolveLLMBody is resolveLLM for requests that carry a model: when the model
// is one of the owner's pool aliases (and the token may use that pool) it
// returns a poolRoute instead of a single target.
func (s *server) resolveLLMBody(w http.ResponseWriter, r *http.Request, wireName string, body []byte) (*llmTarget, *poolRoute, bool) {
	ctx := r.Context()
	node := nodeFrom(ctx)
	if alias := bodyModel(body); alias != "" && s.deps.HubKeys != nil {
		if cp, ok := s.poolByAlias(ctx, node.UserID, alias); ok && s.poolInScope(r, node, cp) {
			live := s.livePool(ctx, node.UserID, cp)
			if len(live.Members) == 0 {
				llmErr(w, wireName, http.StatusConflict, "pool_unusable", "this pool has no hub-stored key to serve it")
				return nil, nil, false
			}
			if rec, ok := w.(*llmRecorder); ok {
				rec.secret, rec.model = "pool:"+cp.ID, "pool:"+cp.Alias
			}
			return nil, &poolRoute{cp: cp, pool: live}, true
		}
	}
	t, ok := s.resolveLLM(w, r, wireName)
	if !ok {
		return nil, nil, false
	}
	return t, nil, true
}

// servePool answers one request through the pool, failing over to the next
// member while nothing has been sent to the node.
func (s *server) servePool(w http.ResponseWriter, r *http.Request, wireName string, ep llmEndpoint, body []byte, route *poolRoute) {
	ctx := r.Context()
	userID := nodeFrom(ctx).UserID
	p := route.pool
	tried := map[string]bool{}
	attempts := 1 + p.RetryBudget
	var last *attemptFail
	waited := false
	for n := 0; n < attempts; {
		if ctx.Err() != nil {
			return
		}
		m, wait, ok := p.Pick(tried)
		if !ok {
			if wait > 0 && wait <= 2*time.Second && !waited {
				waited = true
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
				continue
			}
			break
		}
		// The incoming request was charged in llmBegin (first attempt); every
		// failover attempt is a further upstream call and is charged too.
		// Same counter as the per-request one (persisted when the store can).
		if n >= 1 && !s.spendLLMBudgetBot(ctx, userID, recBot(w)) {
			break
		}
		n++
		tried[m.Key()] = true
		t, rf := s.targetFor(ctx, userID, m.SecretID)
		if rf != nil {
			last = &attemptFail{skip: true, replay: func(w http.ResponseWriter) { llmErr(w, wireName, rf.status, rf.code, rf.msg) }}
			continue
		}
		dep := m.Deployment
		fo := &fwdOpts{deferFail: true, onOK: func(lat time.Duration, tokens int) {
			p.Report(dep, pool.Outcome{Latency: lat, Tokens: tokens})
		}}
		end := p.H.Begin(dep)
		b := setBodyModel(body, m.Model)
		var fail *attemptFail
		switch ep {
		case epChat:
			fail = serveChat(w, r, t, b, fo)
		case epResponses:
			fail = serveResponses(w, r, t, b, fo)
		default:
			fail = serveMessages(w, r, t, b, fo)
		}
		end()
		if fail == nil {
			return
		}
		if !fail.skip {
			p.Report(dep, fail.outcome)
		}
		last = fail
	}
	if last != nil {
		last.replay(w)
		return
	}
	w.Header().Set("Retry-After", "5")
	llmErr(w, wireName, http.StatusTooManyRequests, "rate_limited", "every model in the pool is busy, cooling down or rate limited; try again shortly")
}
