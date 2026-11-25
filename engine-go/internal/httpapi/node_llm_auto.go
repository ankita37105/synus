package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/llm/pool"
)

// Hub LLM proxy: single-key calls, their health, and Auto failover.
//
// Every single-key call reports its outcome to the shared pool health, so a
// key that is rate limited, failing, or out of plan quota (llm.IsQuotaError:
// the whole key cools until the quota resets) is skipped by the cloud Auto
// model and put last by the Auto pick of server runs (mission cycles included).
//
// A run on the Auto model (its scoped token carries the Auto claim) does not
// stop at the first key: when the chosen (key, model) fails before any byte
// reached the node (429, quota, 5xx, network, empty reply), the proxy moves on
// to the next of the owner's hub keys in Auto order (orch.AutoFailover, the
// same trust ranking as the pick), one model per provider first: a provider
// that refuses as a whole (429, quota, bad key) is not retried with its other
// models. The node cannot choose these keys; only the hub fails over, for the
// run's own task.

// maxAutoFailover caps the extra upstream attempts of one Auto request (one
// per provider first, see serveTarget); maxCoolingTries caps the last-resort
// attempts on models the hub is briefly skipping.
const (
	maxAutoFailover = 6
	maxCoolingTries = 2
)

// keyWideFail: the failure refuses every model of the key, not just this one
// (a rate limit, a used-up quota or plan, a rejected key).
func keyWideFail(f *attemptFail) bool {
	if f == nil || f.skip {
		return false
	}
	o := f.outcome
	return o.Quota || o.Status == 429 || o.Status == 402 || o.Status == 401 || o.Status == 403
}

// serveTarget answers one request on target t (see above).
func (s *server) serveTarget(w http.ResponseWriter, r *http.Request, wireName string, ep llmEndpoint, body []byte, t *llmTarget) {
	ctx := r.Context()
	h := s.poolHealth()
	model := bodyModel(body)
	if model == "" {
		model = hubkeys.ModelOrDefault(t.meta)
	}
	primary := pool.Deployment{SecretID: t.secretID, Model: model}
	cl, scoped := claimsFrom(r)
	auto := scoped && cl.Auto && s.orch != nil
	// A streaming Auto request is bounded in time (silent provider failover,
	// node_llm_stale.go) and its client is kept alive while we wait.
	var stale time.Duration
	chainEnd := time.Now().Add(autoChainBudget)
	rec, _ := w.(*llmRecorder) // the audit line follows the attempts' key/model
	if auto && bodyStreams(body) {
		stale = autoStaleAfter
		ka := newKAWriter(w, wireName)
		defer ka.finish()
		w = ka
	}
	var fail *attemptFail
	// An Auto run skips its chosen model while the hub knows it is cooling
	// (rate limited, or its key's quota used up), as long as another works.
	if !auto || !h.Cooling(primary) {
		fail = s.attemptTarget(w, r, ep, t, body, primary, h, stale)
		if fail == nil {
			return
		}
		if !auto || !failoverWorthy(fail) {
			fail.replay(w)
			return
		}
	}
	node := nodeFrom(ctx)
	free := fail == nil // the request's own budget charge is still unused
	tried := map[string]bool{t.secretID + "|" + llm.ModelKey(model): true}
	// Keys this request already used, and keys it saw refuse as a whole (rate
	// limit, used-up quota, bad key): another model of a refusing key would be
	// refused the same way, so the chain moves to the next provider instead.
	usedKey := map[string]bool{}
	deadKey := map[string]bool{}
	if fail != nil {
		usedKey[t.secretID] = true
		if keyWideFail(fail) {
			deadKey[t.secretID] = true
		}
	}
	cands := s.orch.AutoFailover(ctx, node.UserID, node.ID, "")
	extra, coolTries := 0, 0
chain:
	// Pass 1: one healthy model on each provider not used yet, so a rate
	// limited provider with many models cannot use up the whole chain.
	// Pass 2: the other healthy models of providers that did not refuse.
	// Pass 3 (last resort): models the hub is only briefly skipping (a
	// rate limit or a slow reply, not a used-up quota) on other providers;
	// a likely refusal beats a certain one.
	for pass := 1; pass <= 3; pass++ {
		for _, c := range cands {
			if extra >= maxAutoFailover || ctx.Err() != nil {
				break chain
			}
			k := c.SecretID + "|" + llm.ModelKey(c.Model)
			if tried[k] || deadKey[c.SecretID] {
				continue
			}
			dep := pool.Deployment{SecretID: c.SecretID, Model: c.Model}
			cooling := h.Cooling(dep)
			switch pass {
			case 1:
				if usedKey[c.SecretID] || cooling {
					continue
				}
			case 2:
				if cooling {
					continue
				}
			case 3:
				if _, out := h.KeyCooling(c.SecretID); out || usedKey[c.SecretID] || coolTries >= maxCoolingTries {
					continue
				}
				coolTries++
			}
			if stale > 0 {
				// The chain's time budget: later attempts get what is left of it.
				if rem := time.Until(chainEnd); rem < autoMinAttempt {
					break chain
				} else if rem < stale {
					stale = rem
				}
			}
			tried[k] = true
			nt, rf := s.targetFor(ctx, node.UserID, c.SecretID)
			if rf != nil {
				deadKey[c.SecretID] = true
				continue
			}
			if !free && !s.spendLLMBudgetBot(ctx, node.UserID, recBot(w)) {
				break chain
			}
			free = false
			extra++
			usedKey[c.SecretID] = true
			llmAuditf("node_llm user=%s node=%s task=%s auto_failover from=%s/%s to=%s/%s pass=%d", node.UserID, node.ID, cl.Task, t.secretID, model, c.SecretID, c.Model, pass)
			if rec != nil {
				rec.secret, rec.model = c.SecretID, c.Model
			}
			f := s.attemptTarget(w, r, ep, nt, setBodyModel(body, c.Model), dep, h, stale)
			if f == nil {
				return
			}
			fail = f
			if !failoverWorthy(f) {
				break chain
			}
			if keyWideFail(f) {
				deadKey[c.SecretID] = true
			}
		}
	}
	if fail == nil {
		// The chosen model was skipped and nothing else could serve: try it after all.
		if fail = s.attemptTarget(w, r, ep, t, body, primary, h, stale); fail == nil {
			return
		}
	}
	fail.replay(w)
}

// attemptTarget makes one deferred attempt on t and reports it to health.
func (s *server) attemptTarget(w http.ResponseWriter, r *http.Request, ep llmEndpoint, t *llmTarget, body []byte, dep pool.Deployment, h *pool.Health, stale time.Duration) *attemptFail {
	fo := &fwdOpts{deferFail: true, stale: stale, onOK: func(lat time.Duration, tokens int) {
		h.Report(dep, pool.Outcome{Latency: lat, Tokens: tokens}, 0, 0)
	}}
	end := h.Begin(dep)
	var fail *attemptFail
	switch ep {
	case epChat:
		fail = serveChat(w, r, t, body, fo)
	case epResponses:
		fail = serveResponses(w, r, t, body, fo)
	default:
		fail = serveMessages(w, r, t, body, fo)
	}
	end()
	// A provider that rejects the reasoning settings (an effort level or
	// thinking switch it does not know, e.g. DeepSeek refusing "medium") gets
	// the same request once more without them, instead of failing the turn.
	if fail != nil && reasoningReject(fail) {
		if nb, ok := stripReasoning(body); ok {
			end = h.Begin(dep)
			switch ep {
			case epChat:
				fail = serveChat(w, r, t, nb, fo)
			case epResponses:
				fail = serveResponses(w, r, t, nb, fo)
			default:
				fail = serveMessages(w, r, t, nb, fo)
			}
			end()
			if fail == nil {
				llmAuditf("node_llm retried without reasoning params: %s/%s", dep.SecretID, dep.Model)
				return nil
			}
		}
	}
	if fail != nil && !fail.skip {
		o := fail.outcome
		if !o.Quota && fail.msg != "" {
			o.Quota = llm.IsQuotaError(o.Status, fail.msg)
		}
		fail.outcome = o
		// The default cooldown (1 minute) and one allowed failure, as pools without settings.
		h.Report(dep, o, 0, 0)
	}
	return fail
}

// failoverWorthy reports whether another model may succeed where this attempt
// failed. For an Auto run every provider error is: rate limits, used-up
// quotas, outages, network failures, empty replies, bad keys, and also 4xx
// refusals, which are usually model-specific at OpenAI-compatible gateways
// (an unsupported parameter or value, an unknown model id, a smaller context
// window). The chain is capped (maxAutoFailover), so a request every model
// refuses costs a few extra calls, never a loop.
func failoverWorthy(f *attemptFail) bool {
	if f == nil {
		return false
	}
	if f.skip {
		return true
	}
	o := f.outcome
	switch {
	case o.Quota, o.Stale, o.Failed, o.Kind == llm.KindEmpty:
		return true
	case o.Status >= 400:
		return true
	}
	return false
}

// reasoningReject: a 400/422 complaining about the reasoning settings.
func reasoningReject(f *attemptFail) bool {
	if f == nil || f.skip || (f.outcome.Status != 400 && f.outcome.Status != 422) {
		return false
	}
	l := strings.ToLower(f.msg)
	return strings.Contains(l, "reasoning") || strings.Contains(l, "effort") ||
		strings.Contains(l, "thinking") || strings.Contains(l, "chat_template_kwargs")
}

// reasoningKeys are the request fields that carry reasoning settings.
var reasoningKeys = []string{"reasoning_effort", "reasoning", "thinking", "enable_thinking", "chat_template_kwargs"}

// stripReasoning drops the reasoning settings from a JSON request body;
// ok=false when there were none (a retry would change nothing).
func stripReasoning(body []byte) ([]byte, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return body, false
	}
	changed := false
	for _, k := range reasoningKeys {
		if _, ok := m[k]; ok {
			delete(m, k)
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	out, err := json.Marshal(m)
	if err != nil {
		return body, false
	}
	return out, true
}
