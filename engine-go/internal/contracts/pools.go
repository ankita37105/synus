package contracts

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// Model pools: a named group of (key, model) members the hub load-balances
// across and fails over between. The alias (for example "smart") can be used
// anywhere a model name can (cloud chat, server runs, the hub LLM proxy).

// Pool strategies.
const (
	PoolPriority  = "priority"   // lowest priority number first, skipping members in cooldown
	PoolWeighted  = "weighted"   // smooth weighted round-robin
	PoolLeastBusy = "least_busy" // fewest in-flight requests
	PoolLatency   = "latency"    // lowest moving-average latency (with a little exploration)
)

// Pool defaults and limits.
const (
	DefaultPoolAllowedFails = 3
	DefaultPoolCooldownS    = 60
	DefaultPoolRetryBudget  = 2
	MaxPoolMembers          = 32
	MaxPoolsPerUser         = 50
	// PoolAliasAuto is reserved: it is the built-in Auto model.
	PoolAliasAuto = "auto"
)

var poolAliasRe = regexp.MustCompile(`^[a-z0-9._-]{1,32}$`)

// ValidPoolAlias reports whether s is a legal pool alias ([a-z0-9._-]{1,32},
// not the reserved "auto").
func ValidPoolAlias(s string) bool {
	return poolAliasRe.MatchString(s) && s != PoolAliasAuto
}

// ValidPoolStrategy reports whether s names a strategy.
func ValidPoolStrategy(s string) bool {
	switch s {
	case PoolPriority, PoolWeighted, PoolLeastBusy, PoolLatency:
		return true
	}
	return false
}

// PoolMember is one (key, model) deployment of a pool.
type PoolMember struct {
	SecretID string `json:"secret_id"`
	Model    string `json:"model"`
	Weight   int    `json:"weight"`   // weighted strategy; >= 1
	Priority int    `json:"priority"` // priority strategy; lower first
	Enabled  bool   `json:"enabled"`
	RPMLimit *int   `json:"rpm_limit,omitempty"` // requests per minute; nil = unlimited
	TPMLimit *int   `json:"tpm_limit,omitempty"` // tokens per minute; nil = unlimited
}

// Pool is a model pool and its members in display order.
type Pool struct {
	ID           string       `json:"id"`
	UserID       string       `json:"-"`
	Alias        string       `json:"alias"`
	Strategy     string       `json:"strategy"`
	AllowedFails int          `json:"allowed_fails"`
	CooldownS    int          `json:"cooldown_s"`
	RetryBudget  int          `json:"retry_budget"`
	Members      []PoolMember `json:"members"`
	CreatedAt    time.Time    `json:"created_at"`
}

// Normalize fills defaults and trims fields; it does not validate references.
func (p *Pool) Normalize() {
	p.Alias = strings.ToLower(strings.TrimSpace(p.Alias))
	p.Strategy = strings.ToLower(strings.TrimSpace(p.Strategy))
	if p.Strategy == "" {
		p.Strategy = PoolPriority
	}
	if p.AllowedFails <= 0 {
		p.AllowedFails = DefaultPoolAllowedFails
	}
	if p.CooldownS <= 0 {
		p.CooldownS = DefaultPoolCooldownS
	}
	if p.RetryBudget < 0 {
		p.RetryBudget = DefaultPoolRetryBudget
	}
	for i := range p.Members {
		m := &p.Members[i]
		m.SecretID = strings.TrimSpace(m.SecretID)
		m.Model = strings.TrimSpace(m.Model)
		if m.Weight <= 0 {
			m.Weight = 1
		}
	}
}

// PoolStore persists model pools. It is separate from Store so existing fakes
// keep compiling; both real stores implement it. Members whose secret was
// deleted disappear with it (ON DELETE CASCADE) and are never returned.
type PoolStore interface {
	// CreatePool inserts the pool (ID, UserID, Alias required). ErrConflict if
	// the user already has the alias.
	CreatePool(ctx context.Context, p Pool) (Pool, error)
	// GetPool returns one of userID's pools; ErrNotFound otherwise.
	GetPool(ctx context.Context, userID, id string) (Pool, error)
	// GetPoolByAlias returns the user's pool with that alias; ErrNotFound otherwise.
	GetPoolByAlias(ctx context.Context, userID, alias string) (Pool, error)
	// ListPools returns the user's pools oldest first.
	ListPools(ctx context.Context, userID string) ([]Pool, error)
	// UpdatePool replaces the pool's settings and member list. ErrNotFound if
	// absent, ErrConflict if the new alias is taken.
	UpdatePool(ctx context.Context, p Pool) (Pool, error)
	// DeletePool removes the pool and its members; ErrNotFound if absent.
	DeletePool(ctx context.Context, userID, id string) error
}
