package pool

import (
	"math/rand"
	"sort"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Member is one deployment of a pool with its balancing settings.
type Member struct {
	Deployment
	Weight   int
	Priority int
	Enabled  bool
	RPM, TPM int // 0 = unlimited
}

// Config is a pool's behaviour.
type Config struct {
	Alias        string
	Strategy     string // contracts.PoolPriority ...
	AllowedFails int
	Cooldown     time.Duration
	RetryBudget  int // extra members tried after the first fails
	Members      []Member
}

// FromContract converts a stored pool.
func FromContract(p contracts.Pool) Config {
	c := Config{Alias: p.Alias, Strategy: p.Strategy, AllowedFails: p.AllowedFails,
		Cooldown: time.Duration(p.CooldownS) * time.Second, RetryBudget: p.RetryBudget}
	for _, m := range p.Members {
		mm := Member{Deployment: Deployment{SecretID: m.SecretID, Model: m.Model}, Weight: m.Weight, Priority: m.Priority, Enabled: m.Enabled}
		if m.RPMLimit != nil && *m.RPMLimit > 0 {
			mm.RPM = *m.RPMLimit
		}
		if m.TPMLimit != nil && *m.TPMLimit > 0 {
			mm.TPM = *m.TPMLimit
		}
		c.Members = append(c.Members, mm)
	}
	return c
}

// Rand is the random source of the latency strategy (*math/rand.Rand fits).
type Rand interface {
	Float64() float64
	Intn(n int) int
}

// Explore is the share of latency-strategy picks that try a random member.
const Explore = 0.1

// Pool picks members according to its strategy. Create with New; share the
// Health between pools of one process so cooldowns apply everywhere.
type Pool struct {
	Config
	H *Health

	mu   sync.Mutex
	cur  map[string]int // smooth weighted round-robin state
	rng  Rand
	seed bool
}

// New builds a Pool over h (a nil h gets a private Health). rng may be nil.
func New(cfg Config, h *Health, rng Rand) *Pool {
	if h == nil {
		h = NewHealth(nil)
	}
	if cfg.AllowedFails <= 0 {
		cfg.AllowedFails = contracts.DefaultPoolAllowedFails
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = time.Duration(contracts.DefaultPoolCooldownS) * time.Second
	}
	if cfg.Strategy == "" {
		cfg.Strategy = contracts.PoolPriority
	}
	if rng == nil {
		rng = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	for i := range cfg.Members {
		if cfg.Members[i].Weight <= 0 {
			cfg.Members[i].Weight = 1
		}
	}
	return &Pool{Config: cfg, H: h, cur: map[string]int{}, rng: rng}
}

// Report forwards an outcome to the shared health with this pool's settings.
func (p *Pool) Report(d Deployment, o Outcome) { p.H.Report(d, o, p.Cooldown, p.AllowedFails) }

// Pick returns the next member not in exclude. When none is usable right now
// ok is false and wait is how long until one might be (negative: never, the
// pool has no member left to try).
func (p *Pool) Pick(exclude map[string]bool) (m Member, wait time.Duration, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.H
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()

	type cand struct {
		Member
		mh *memberHealth
		i  int
	}
	var avail []cand
	soonest := time.Duration(-1)
	for i, mem := range p.Members {
		if !mem.Enabled || exclude[mem.Key()] {
			continue
		}
		mh := h.get(mem.Key())
		ensureBuckets(mh, mem, now)
		w := time.Duration(0)
		if mh.disabled.After(now) {
			w = mh.disabled.Sub(now)
		}
		if mh.cooldown.After(now) {
			if d := mh.cooldown.Sub(now); d > w {
				w = d
			}
		}
		if mh.rpm != nil {
			if d := mh.rpm.wait(now, 1); d > w {
				w = d
			}
		}
		if mh.tpm != nil {
			if d := mh.tpm.wait(now, 1); d > w { // in debt: wait until positive
				w = d
			}
		}
		if w > 0 {
			if soonest < 0 || w < soonest {
				soonest = w
			}
			continue
		}
		avail = append(avail, cand{mem, mh, i})
	}
	if len(avail) == 0 {
		return Member{}, soonest, false
	}

	var best int
	switch p.Strategy {
	case contracts.PoolWeighted:
		total := 0
		for _, c := range avail {
			p.cur[c.Key()] += c.Weight
			total += c.Weight
		}
		best = 0
		for i, c := range avail {
			if p.cur[c.Key()] > p.cur[avail[best].Key()] {
				best = i
			}
		}
		p.cur[avail[best].Key()] -= total
	case contracts.PoolLeastBusy:
		best = 0
		for i, c := range avail {
			b := avail[best]
			if c.mh.inflight < b.mh.inflight || (c.mh.inflight == b.mh.inflight && c.mh.lastPick < b.mh.lastPick) {
				best = i
			}
		}
	case contracts.PoolLatency:
		best = -1
		for i, c := range avail {
			if c.mh.ewma == 0 { // never measured: try it
				best = i
				break
			}
		}
		if best < 0 {
			if len(avail) > 1 && p.rng.Float64() < Explore {
				best = p.rng.Intn(len(avail))
			} else {
				best = 0
				for i, c := range avail {
					if c.mh.ewma < avail[best].mh.ewma {
						best = i
					}
				}
			}
		}
	default: // priority
		best = 0
		for i, c := range avail {
			b := avail[best]
			if c.Priority < b.Priority {
				best = i
			}
		}
	}
	c := avail[best]
	if c.mh.rpm != nil {
		c.mh.rpm.level--
	}
	h.pick++
	c.mh.lastPick = h.pick
	return c.Member, 0, true
}

func ensureBuckets(mh *memberHealth, m Member, now time.Time) {
	if m.RPM > 0 {
		if mh.rpm == nil || mh.rpm.cap != float64(m.RPM) {
			mh.rpm = &bucket{level: float64(m.RPM), cap: float64(m.RPM), rate: float64(m.RPM) / 60, at: now}
		}
	} else {
		mh.rpm = nil
	}
	if m.TPM > 0 {
		if mh.tpm == nil || mh.tpm.cap != float64(m.TPM) {
			mh.tpm = &bucket{level: float64(m.TPM), cap: float64(m.TPM), rate: float64(m.TPM) / 60, at: now}
		}
	} else {
		mh.tpm = nil
	}
}

// Models lists the distinct model ids of the enabled members, in order.
func (p *Pool) Models() []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range p.Members {
		if m.Enabled && !seen[m.Model] {
			seen[m.Model] = true
			out = append(out, m.Model)
		}
	}
	return out
}

// Others returns the enabled members other than d, healthy ones first, then by
// priority order; used to build a fallback chain for a fixed model.
func (p *Pool) Others(d Deployment) []Member {
	var out []Member
	for _, m := range p.Members {
		if m.Enabled && m.Key() != d.Key() {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ci, cj := p.H.Cooling(out[i].Deployment), p.H.Cooling(out[j].Deployment)
		if ci != cj {
			return !ci
		}
		return out[i].Priority < out[j].Priority
	})
	return out
}

// Contains reports whether d is an enabled member.
func (p *Pool) Contains(d Deployment) bool {
	for _, m := range p.Members {
		if m.Enabled && m.Key() == d.Key() {
			return true
		}
	}
	return false
}
