package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/llm/pool"
)

// Model pools (docs/SYNUS-API.md "Model pools"): a named group of (key, model)
// members. The alias works wherever a model name does; the hub balances over
// the members and fails over before any output is delivered.

func (s *server) registerPools(mux *http.ServeMux) {
	mux.Handle("GET /api/pools", s.auth(http.HandlerFunc(s.handleListPools)))
	mux.Handle("POST /api/pools", s.auth(http.HandlerFunc(s.handleCreatePool)))
	mux.Handle("PUT /api/pools/{id}", s.auth(http.HandlerFunc(s.handleUpdatePool)))
	mux.Handle("DELETE /api/pools/{id}", s.auth(http.HandlerFunc(s.handleDeletePool)))
	mux.Handle("POST /api/pools/{id}/test", s.auth(http.HandlerFunc(s.handleTestPool)))
	mux.Handle("GET /api/pools/{id}/health", s.auth(http.HandlerFunc(s.handlePoolHealth)))
}

// ---- runtime: shared health and cached pools ----

type poolEntry struct {
	sig string
	p   *pool.Pool
}

// poolHubState is the per-server pool runtime: one Health shared by the cloud
// agent and the hub proxy (cooldowns apply everywhere) and the live pools
// (their balancing state survives between requests).
type poolHubState struct {
	health *pool.Health
	mu     sync.Mutex
	pools  map[string]poolEntry
}

var poolHubs sync.Map // *server -> *poolHubState

func (s *server) poolRT() *poolHubState {
	if v, ok := poolHubs.Load(s); ok {
		return v.(*poolHubState)
	}
	v, _ := poolHubs.LoadOrStore(s, &poolHubState{health: pool.NewHealth(nil), pools: map[string]poolEntry{}})
	return v.(*poolHubState)
}

// poolHealth is the health tracker shared by every pool and Auto on this hub.
func (s *server) poolHealth() *pool.Health { return s.poolRT().health }

func (s *server) poolStore() contracts.PoolStore {
	ps, _ := s.deps.Store.(contracts.PoolStore)
	return ps
}

// hubMembers returns cp's members that can be served by the hub (hub-stored model keys).
func (s *server) hubMembers(ctx context.Context, userID string, cp contracts.Pool) []contracts.PoolMember {
	secs, err := s.deps.Store.ListSecrets(ctx, userID)
	if err != nil {
		return nil
	}
	hub := map[string]bool{}
	for _, sec := range secs {
		if sec.Kind == "model" && hubkeys.ParseMeta(sec.Meta).Storage == "hub" {
			hub[sec.ID] = true
		}
	}
	var out []contracts.PoolMember
	for _, m := range cp.Members {
		if hub[m.SecretID] {
			out = append(out, m)
		}
	}
	return out
}

// livePool returns the (cached) runtime pool for cp restricted to hub-stored members.
func (s *server) livePool(ctx context.Context, userID string, cp contracts.Pool) *pool.Pool {
	cp.Members = s.hubMembers(ctx, userID, cp)
	raw, _ := json.Marshal(cp)
	sig := string(raw)
	rt := s.poolRT()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if e, ok := rt.pools[cp.ID]; ok && e.sig == sig {
		return e.p
	}
	p := pool.New(pool.FromContract(cp), rt.health, nil)
	rt.pools[cp.ID] = poolEntry{sig: sig, p: p}
	return p
}

// poolByAlias finds the user's pool with that alias ("auto" is never a pool).
func (s *server) poolByAlias(ctx context.Context, userID, alias string) (contracts.Pool, bool) {
	alias = strings.ToLower(strings.TrimSpace(alias))
	ps := s.poolStore()
	if ps == nil || alias == "" || alias == contracts.PoolAliasAuto || !contracts.ValidPoolAlias(alias) {
		return contracts.Pool{}, false
	}
	cp, err := ps.GetPoolByAlias(ctx, userID, alias)
	if err != nil {
		return contracts.Pool{}, false
	}
	return cp, true
}

// poolClient is the llm.Client of a runtime pool for userID.
func (s *server) poolClient(userID string, p *pool.Pool) *pool.Client {
	return &pool.Client{Pool: p, Build: func(ctx context.Context, secretID string) (llm.Client, error) {
		return hubkeys.ClientFor(ctx, s.deps.HubKeys, userID, secretID)
	}}
}

// ---- API ----

type poolMemberIn struct {
	SecretID string `json:"secret_id"`
	Model    string `json:"model"`
	Weight   *int   `json:"weight"`
	Priority *int   `json:"priority"`
	Enabled  *bool  `json:"enabled"`
	RPMLimit *int   `json:"rpm_limit"`
	TPMLimit *int   `json:"tpm_limit"`
}

type poolIn struct {
	Alias        *string         `json:"alias"`
	Strategy     *string         `json:"strategy"`
	AllowedFails *int            `json:"allowed_fails"`
	CooldownS    *int            `json:"cooldown_s"`
	RetryBudget  *int            `json:"retry_budget"`
	Members      *[]poolMemberIn `json:"members"`
}

type poolMemberOut struct {
	contracts.PoolMember
	Storage string `json:"storage,omitempty"`
	Label   string `json:"label,omitempty"`
}

type poolOut struct {
	contracts.Pool
	Members []poolMemberOut `json:"members"`
}

func (s *server) poolView(ctx context.Context, userID string, ps ...contracts.Pool) []poolOut {
	label, storage := map[string]string{}, map[string]string{}
	if secs, err := s.deps.Store.ListSecrets(ctx, userID); err == nil {
		for _, sec := range secs {
			label[sec.ID] = sec.Label
			storage[sec.ID] = hubkeys.ParseMeta(sec.Meta).Storage
		}
	}
	out := make([]poolOut, 0, len(ps))
	for _, p := range ps {
		o := poolOut{Pool: p, Members: []poolMemberOut{}}
		for _, m := range p.Members {
			o.Members = append(o.Members, poolMemberOut{PoolMember: m, Storage: storage[m.SecretID], Label: label[m.SecretID]})
		}
		out = append(out, o)
	}
	return out
}

func poolStoreUnavailable(w http.ResponseWriter) {
	writeErrCode(w, http.StatusServiceUnavailable, "pools_unavailable", "model pools are not available on this hub")
}

// buildPool validates in on top of base (the existing pool for PUT, zero for POST).
func (s *server) buildPool(ctx context.Context, userID string, base contracts.Pool, in poolIn) (contracts.Pool, string, string) {
	p := base
	p.UserID = userID
	if in.Alias != nil {
		p.Alias = strings.ToLower(strings.TrimSpace(*in.Alias))
	}
	if p.Alias == contracts.PoolAliasAuto {
		return p, "alias_reserved", `"auto" is reserved for the built-in Auto model`
	}
	if !contracts.ValidPoolAlias(p.Alias) {
		return p, "invalid_alias", "alias must be 1-32 characters of a-z, 0-9, dot, dash or underscore"
	}
	if in.Strategy != nil {
		p.Strategy = strings.ToLower(strings.TrimSpace(*in.Strategy))
	}
	if p.Strategy == "" {
		p.Strategy = contracts.PoolPriority
	}
	if !contracts.ValidPoolStrategy(p.Strategy) {
		return p, "invalid_strategy", "strategy must be priority, weighted, least_busy or latency"
	}
	if in.AllowedFails != nil {
		p.AllowedFails = *in.AllowedFails
	}
	if in.CooldownS != nil {
		p.CooldownS = *in.CooldownS
	}
	if in.RetryBudget != nil {
		p.RetryBudget = *in.RetryBudget
	}
	if p.AllowedFails == 0 {
		p.AllowedFails = contracts.DefaultPoolAllowedFails
	}
	if p.CooldownS == 0 {
		p.CooldownS = contracts.DefaultPoolCooldownS
	}
	if base.ID == "" && in.RetryBudget == nil {
		p.RetryBudget = contracts.DefaultPoolRetryBudget
	}
	if p.AllowedFails < 1 || p.AllowedFails > 100 || p.CooldownS < 1 || p.CooldownS > 3600 || p.RetryBudget < 0 || p.RetryBudget > 10 {
		return p, "invalid_settings", "allowed_fails 1-100, cooldown_s 1-3600, retry_budget 0-10"
	}
	if in.Members != nil {
		if len(*in.Members) > contracts.MaxPoolMembers {
			return p, "too_many_members", fmt.Sprintf("a pool holds at most %d members", contracts.MaxPoolMembers)
		}
		secs, err := s.deps.Store.ListSecrets(ctx, userID)
		if err != nil {
			return p, "internal", "could not load model keys"
		}
		models := map[string]bool{}
		for _, sec := range secs {
			if sec.Kind == "model" {
				models[sec.ID] = true
			}
		}
		p.Members = nil
		seen := map[string]bool{}
		for _, mi := range *in.Members {
			m := contracts.PoolMember{SecretID: strings.TrimSpace(mi.SecretID), Model: strings.TrimSpace(mi.Model), Weight: 1, Enabled: true}
			if !models[m.SecretID] {
				return p, "secret_not_found", "a member names a model key that does not exist"
			}
			if m.Model == "" || len(m.Model) > 200 || strings.ContainsFunc(m.Model, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
				return p, "invalid_member", "each member needs a model name (up to 200 characters)"
			}
			if seen[m.SecretID+"|"+m.Model] {
				return p, "invalid_member", "the same key and model appear twice"
			}
			seen[m.SecretID+"|"+m.Model] = true
			if mi.Weight != nil {
				m.Weight = *mi.Weight
			}
			if mi.Priority != nil {
				m.Priority = *mi.Priority
			}
			if mi.Enabled != nil {
				m.Enabled = *mi.Enabled
			}
			if m.Weight < 1 || m.Weight > 1000 || m.Priority < -1000 || m.Priority > 1000 {
				return p, "invalid_member", "weight must be 1-1000 and priority -1000..1000"
			}
			for _, lim := range []*int{mi.RPMLimit, mi.TPMLimit} {
				if lim != nil && (*lim < 1 || *lim > 100_000_000) {
					return p, "invalid_member", "rpm_limit and tpm_limit must be positive"
				}
			}
			m.RPMLimit, m.TPMLimit = mi.RPMLimit, mi.TPMLimit
			p.Members = append(p.Members, m)
		}
	}
	return p, "", ""
}

func (s *server) handleListPools(w http.ResponseWriter, r *http.Request) {
	ps := s.poolStore()
	if ps == nil {
		poolStoreUnavailable(w)
		return
	}
	userID := userIDFrom(r.Context())
	list, err := ps.ListPools(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load pools")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": s.poolView(r.Context(), userID, list...)})
}

func (s *server) handleCreatePool(w http.ResponseWriter, r *http.Request) {
	ps := s.poolStore()
	if ps == nil {
		poolStoreUnavailable(w)
		return
	}
	var in poolIn
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	if in.Alias == nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_alias", "alias is required")
		return
	}
	if in.Members == nil || len(*in.Members) == 0 {
		writeErrCode(w, http.StatusBadRequest, "pool_empty", "a pool needs at least one member")
		return
	}
	if existing, err := ps.ListPools(ctx, userID); err == nil && len(existing) >= contracts.MaxPoolsPerUser {
		writeErrCode(w, http.StatusConflict, "too_many_pools", fmt.Sprintf("at most %d pools per account", contracts.MaxPoolsPerUser))
		return
	}
	p, code, msg := s.buildPool(ctx, userID, contracts.Pool{}, in)
	if code != "" {
		status := http.StatusBadRequest
		if code == "secret_not_found" {
			status = http.StatusNotFound
		}
		writeErrCode(w, status, code, msg)
		return
	}
	p.ID = randomHex(16)
	created, err := ps.CreatePool(ctx, p)
	if errors.Is(err, contracts.ErrConflict) {
		writeErrCode(w, http.StatusConflict, "alias_taken", "you already have a pool with that alias")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create the pool")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"pool": s.poolView(ctx, userID, created)[0]})
}

func (s *server) handleUpdatePool(w http.ResponseWriter, r *http.Request) {
	ps := s.poolStore()
	if ps == nil {
		poolStoreUnavailable(w)
		return
	}
	var in poolIn
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	cur, err := ps.GetPool(ctx, userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "pool_not_found", "no such pool")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the pool")
		return
	}
	p, code, msg := s.buildPool(ctx, userID, cur, in)
	if code != "" {
		status := http.StatusBadRequest
		if code == "secret_not_found" {
			status = http.StatusNotFound
		}
		writeErrCode(w, status, code, msg)
		return
	}
	if len(p.Members) == 0 {
		writeErrCode(w, http.StatusBadRequest, "pool_empty", "a pool needs at least one member")
		return
	}
	updated, err := ps.UpdatePool(ctx, p)
	switch {
	case errors.Is(err, contracts.ErrConflict):
		writeErrCode(w, http.StatusConflict, "alias_taken", "you already have a pool with that alias")
		return
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "pool_not_found", "no such pool")
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "could not update the pool")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pool": s.poolView(ctx, userID, updated)[0]})
}

func (s *server) handleDeletePool(w http.ResponseWriter, r *http.Request) {
	ps := s.poolStore()
	if ps == nil {
		poolStoreUnavailable(w)
		return
	}
	userID := userIDFrom(r.Context())
	id := r.PathValue("id")
	err := ps.DeletePool(r.Context(), userID, id)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "pool_not_found", "no such pool")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not delete the pool")
		return
	}
	rt := s.poolRT()
	rt.mu.Lock()
	delete(rt.pools, id)
	rt.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

type poolTestResult struct {
	SecretID  string `json:"secret_id"`
	Model     string `json:"model"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// handleTestPool sends a 1-token request to every member in parallel.
func (s *server) handleTestPool(w http.ResponseWriter, r *http.Request) {
	ps := s.poolStore()
	if ps == nil {
		poolStoreUnavailable(w)
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	if !s.secretTestLimiter.Allow("pool:" + userID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many pool tests; try again in a minute")
		return
	}
	cp, err := ps.GetPool(ctx, userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "pool_not_found", "no such pool")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the pool")
		return
	}
	if s.deps.HubKeys == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "hub_keys_unavailable", "hub-stored keys are not available")
		return
	}
	hub := map[string]bool{}
	for _, m := range s.hubMembers(ctx, userID, cp) {
		hub[m.SecretID] = true
	}
	live := s.livePool(ctx, userID, cp)
	results := make([]poolTestResult, len(cp.Members))
	var wg sync.WaitGroup
	tctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	for i, m := range cp.Members {
		results[i] = poolTestResult{SecretID: m.SecretID, Model: m.Model}
		if !hub[m.SecretID] {
			results[i].Error = "this key is locked to your server and cannot be tested from the hub"
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := hubkeys.ClientFor(tctx, s.deps.HubKeys, userID, m.SecretID)
			if err != nil || c == nil {
				results[i].Error = "the stored key could not be used; re-enter it"
				return
			}
			dep := pool.Deployment{SecretID: m.SecretID, Model: m.Model}
			start := time.Now()
			_, usage, err := c.Stream(tctx, llm.Request{Model: m.Model, MaxTokens: 1,
				Messages: []llm.Message{{Role: "user", Content: "Reply with: ok"}}}, func(llm.Delta) error { return nil })
			lat := time.Since(start)
			results[i].LatencyMS = lat.Milliseconds()
			// An empty reply to a 1-token probe still proves the key works.
			if err == nil || llm.KindOf(err) == llm.KindEmpty || llm.KindOf(err) == llm.KindTruncatedReasoning {
				results[i].OK = true
				live.Report(dep, pool.Outcome{Latency: lat, Tokens: usage.InputTokens + usage.OutputTokens})
				s.poolHealth().Reset(dep) // a passing test re-enables the member
				return
			}
			live.Report(dep, pool.OutcomeOf(err, 0, usage))
			results[i].Error = llm.ScrubKeys(publicLLMError(err))
		}()
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

type poolHealthMember struct {
	SecretID      string     `json:"secret_id"`
	Model         string     `json:"model"`
	Enabled       bool       `json:"enabled"`
	State         string     `json:"state"` // ok | cooldown | auth_failed | off | server_locked
	Fails         int        `json:"fails"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"`
	AuthFailed    bool       `json:"auth_failed,omitempty"`
	InFlight      int        `json:"in_flight"`
	LatencyMS     float64    `json:"latency_ms,omitempty"`
	Successes     int64      `json:"successes"`
	Failures      int64      `json:"failures"`
	LastError     string     `json:"last_error,omitempty"`
}

func (s *server) handlePoolHealth(w http.ResponseWriter, r *http.Request) {
	ps := s.poolStore()
	if ps == nil {
		poolStoreUnavailable(w)
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	cp, err := ps.GetPool(ctx, userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "pool_not_found", "no such pool")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the pool")
		return
	}
	hub := map[string]bool{}
	for _, m := range s.hubMembers(ctx, userID, cp) {
		hub[m.SecretID] = true
	}
	out := make([]poolHealthMember, 0, len(cp.Members))
	for _, m := range cp.Members {
		st := s.poolHealth().Snapshot(pool.Deployment{SecretID: m.SecretID, Model: m.Model})
		hm := poolHealthMember{SecretID: m.SecretID, Model: m.Model, Enabled: m.Enabled, State: "ok", Fails: st.Fails,
			AuthFailed: st.AuthFailed, InFlight: st.InFlight, LatencyMS: st.LatencyMS, Successes: st.Successes,
			Failures: st.Failures, LastError: st.LastError}
		switch {
		case !hub[m.SecretID]:
			hm.State = "server_locked"
		case !m.Enabled:
			hm.State = "off"
		case st.AuthFailed:
			hm.State = "auth_failed"
		case !st.CooldownUntil.IsZero():
			hm.State = "cooldown"
		}
		if !st.CooldownUntil.IsZero() {
			t := st.CooldownUntil
			hm.CooldownUntil = &t
		}
		out = append(out, hm)
	}
	writeJSON(w, http.StatusOK, map[string]any{"pool_id": cp.ID, "alias": cp.Alias, "strategy": cp.Strategy, "members": out})
}

// poolModelEntries are the virtual GET /api/models entries for the user's pools.
func (s *server) poolModelEntries(ctx context.Context, userID string) []modelEntry {
	ps := s.poolStore()
	if ps == nil {
		return nil
	}
	list, err := ps.ListPools(ctx, userID)
	if err != nil {
		return nil
	}
	out := make([]modelEntry, 0, len(list))
	for _, p := range list {
		out = append(out, modelEntry{Provider: "pool", Model: p.Alias, Label: "Pool: " + p.Alias, Storage: "pool", Pool: true})
	}
	return out
}
