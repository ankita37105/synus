package orch

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Model pools on server runs. The user picks a pool alias as the model: the run
// frame carries model = alias on a hub-stored member's secret, so the node
// calls the hub LLM proxy with the alias and the hub balances over the members.
// Members that only live on servers (sealed keys) cannot be reached through
// the proxy; they are sent as run.fallbacks and the link writes them into the
// agent's fallback chain.

// ScopeIn describes the run a scoped hub-LLM token is minted for.
type ScopeIn struct {
	UserID, NodeID, TaskID string
	// SecretID is the one key the run may use, or PoolID the pool it may use
	// (exactly one is set).
	SecretID, PoolID string
	// Auto marks a run on the Auto model: the hub proxy may then fail over to
	// the user's other hub keys when the chosen one is rate limited or out of quota.
	Auto    bool
	Expires time.Time
}

// ScopeMinter signs a per-task hub-LLM token (httpapi owns the key).
type ScopeMinter func(ScopeIn) string

// scopeTTL bounds a run's scoped token.
const scopeTTL = 24 * time.Hour

// SetScopeMinter makes runs carry a per-task, per-secret/pool hub-LLM token.
func (o *Orch) SetScopeMinter(m ScopeMinter) { o.scope = m }

// poolFor returns the user's pool named by model (an alias), if any.
func (o *Orch) poolFor(ctx context.Context, userID, model string) (contracts.Pool, bool) {
	model = strings.ToLower(strings.TrimSpace(model))
	ps, ok := o.st.(contracts.PoolStore)
	if !ok || !contracts.ValidPoolAlias(model) {
		return contracts.Pool{}, false
	}
	cp, err := ps.GetPoolByAlias(ctx, userID, model)
	if err != nil {
		return contracts.Pool{}, false
	}
	return cp, true
}

// poolSecret picks the model key that carries a run for pool cp on node: the
// first enabled member usable there, hub-stored members first (the proxy then
// balances over all of them).
func (o *Orch) poolSecret(ctx context.Context, in ResolveIn, node contracts.Node, cp contracts.Pool) (contracts.Secret, *Error) {
	var sealed *contracts.Secret
	for _, m := range cp.Members {
		if !m.Enabled {
			continue
		}
		sec, err := o.st.GetSecret(ctx, in.UserID, m.SecretID)
		if err != nil || sec.Kind != "model" {
			continue
		}
		if hubStored(sec) {
			if canProxy(node) {
				return sec, nil
			}
			continue
		}
		if sealed == nil {
			if on, err := o.st.ModelSecretOnNode(ctx, in.UserID, sec.ID, node.ID); err == nil && on {
				s := sec
				sealed = &s
			}
		}
	}
	if sealed != nil {
		return *sealed, nil
	}
	e := notReady("no_model", node, wire.ReasonNoModelKey, "none of this pool's keys can run on this server")
	e.Status = http.StatusBadRequest
	return contracts.Secret{}, e
}

// modelFor is the package-level modelFor with pool aliases: for a hub-stored
// key the alias itself (the proxy resolves it); for a sealed key the member's
// own model name.
func (o *Orch) modelFor(ctx context.Context, in ResolveIn, sec contracts.Secret) (string, error) {
	if cp, ok := o.poolFor(ctx, in.UserID, in.Model); ok {
		if hubStored(sec) {
			return cp.Alias, nil
		}
		for _, m := range cp.Members {
			if m.SecretID == sec.ID && m.Enabled {
				return m.Model, nil
			}
		}
		return "", errf(http.StatusBadRequest, "model_required", "choose a model")
	}
	return modelFor(in, sec)
}

// scopeRun adds the per-task hub-LLM token and the pool's node-local fallbacks
// to the run frame. It never fails a run: without a minter (or for a key that
// lives on the server) the node simply uses its legacy credential.
func (o *Orch) scopeRun(ctx context.Context, t contracts.Task, run *wire.RunData) {
	sec, err := o.st.GetSecret(ctx, t.UserID, run.Model.SecretID)
	if err != nil {
		return
	}
	cp, isPool := o.poolFor(ctx, t.UserID, t.Model)
	if hubStored(sec) && o.scope != nil {
		in := ScopeIn{UserID: t.UserID, NodeID: t.NodeID, TaskID: t.ID, Expires: time.Now().Add(scopeTTL)}
		in.Auto = len(run.Models) > 0
		if isPool {
			in.PoolID = cp.ID
		} else {
			in.SecretID = sec.ID
		}
		run.LLMToken = o.scope(in)
	}
	if !isPool {
		return
	}
	for _, m := range cp.Members {
		if !m.Enabled || m.SecretID == run.Model.SecretID {
			continue
		}
		ms, err := o.st.GetSecret(ctx, t.UserID, m.SecretID)
		if err != nil || ms.Kind != "model" || hubStored(ms) {
			continue // hub members are balanced by the proxy
		}
		if on, err := o.st.ModelSecretOnNode(ctx, t.UserID, ms.ID, t.NodeID); err != nil || !on {
			continue
		}
		run.Fallbacks = append(run.Fallbacks, wire.RunFallback{SecretID: ms.ID, Model: m.Model})
	}
}
