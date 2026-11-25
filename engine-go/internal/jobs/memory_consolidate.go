package jobs

import (
	"context"
	"log"
	"math/rand"
	"sort"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Nightly memory consolidation (Phase 4 memory design). Once a day each hub
// walks the users that have memories, merges near-duplicates, retires stale
// agent memories and decays unused ones (contracts.MemoryConsolidator), and
// prunes the bot-rule review log (contracts.BotRuleStore.PruneReviews). It
// runs in-process on every hub replica: consolidation is idempotent, so a
// second replica finds nothing to do.

// MemoryNightlyOptions tunes the job. Zero values pick the defaults.
type MemoryNightlyOptions struct {
	// Every is the period between runs (default 24h).
	Every time.Duration
	// FirstDelay is the wait before the first run, plus up to FirstJitter
	// (defaults 5m and 5m).
	FirstDelay  time.Duration
	FirstJitter time.Duration
	// MaxUsers caps the users consolidated per run (default 500); the rest wait
	// for the next night (the walk resumes where it stopped).
	MaxUsers int
	// Budget caps the wall time of one run (default 30m).
	Budget time.Duration
	// PerUser caps one user's consolidation (default 2m).
	PerUser time.Duration
	// ReviewKeep is how long review_log entries are kept (default 90 days).
	ReviewKeep time.Duration

	Now  func() time.Time
	Logf func(format string, a ...any)
	// Rand returns a value in [0,1) for the jitter (default math/rand).
	Rand func() float64
}

func (o MemoryNightlyOptions) withDefaults() MemoryNightlyOptions {
	if o.Every <= 0 {
		o.Every = 24 * time.Hour
	}
	if o.FirstDelay <= 0 {
		o.FirstDelay = 5 * time.Minute
	}
	if o.FirstJitter <= 0 {
		o.FirstJitter = 5 * time.Minute
	}
	if o.MaxUsers <= 0 {
		o.MaxUsers = 500
	}
	if o.Budget <= 0 {
		o.Budget = 30 * time.Minute
	}
	if o.PerUser <= 0 {
		o.PerUser = 2 * time.Minute
	}
	if o.ReviewKeep <= 0 {
		o.ReviewKeep = 90 * 24 * time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logf == nil {
		o.Logf = log.Printf
	}
	if o.Rand == nil {
		o.Rand = rand.Float64
	}
	return o
}

// MemoryNightly is the job. Create with NewMemoryNightly; Start runs the loop.
type MemoryNightly struct {
	st  any
	opt MemoryNightlyOptions

	mu     sync.Mutex
	resume string // last user id handled when a run was cut short ("" = start over)
}

// NewMemoryNightly builds the job over st; it returns nil when the store has
// neither a memory consolidator nor a review log to prune.
func NewMemoryNightly(st any, opt MemoryNightlyOptions) *MemoryNightly {
	_, mc := st.(contracts.MemoryConsolidator)
	_, rs := st.(contracts.BotRuleStore)
	if !mc && !rs {
		return nil
	}
	return &MemoryNightly{st: st, opt: opt.withDefaults()}
}

// Start runs the loop until ctx ends or the returned stop func is called (it
// waits for a run in progress to notice the cancel).
func (j *MemoryNightly) Start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait := j.opt.FirstDelay + time.Duration(j.opt.Rand()*float64(j.opt.FirstJitter))
		for {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			j.RunOnce(ctx)
			// Every night, give or take a few minutes so replicas drift apart.
			wait = j.opt.Every + time.Duration((j.opt.Rand()-0.5)*float64(j.opt.FirstJitter))
		}
	}()
	return func() { cancel(); <-done }
}

// MemoryNightlyReport is what one run did.
type MemoryNightlyReport struct {
	Users  int // users consolidated
	Failed int
	contracts.ConsolidateReport
	Reviews int  // review_log entries pruned
	Partial bool // stopped at MaxUsers or the time budget; the next run resumes
}

// RunOnce does one pass (exported for tests and manual triggers).
func (j *MemoryNightly) RunOnce(ctx context.Context) MemoryNightlyReport {
	var rep MemoryNightlyReport
	opt := j.opt
	start := opt.Now()
	if mc, ok := j.st.(contracts.MemoryConsolidator); ok {
		users, err := mc.MemoryUsers(ctx)
		if err != nil {
			opt.Logf("memory nightly: list users: %v", err)
		}
		sort.Strings(users)
		j.mu.Lock()
		resume := j.resume
		j.mu.Unlock()
		// Resume after the last user a cut-short run reached; a finished run starts over next night.
		i := 0
		if resume != "" {
			i = sort.SearchStrings(users, resume)
			if i < len(users) && users[i] == resume {
				i++
			}
		}
		order := users[min(i, len(users)):]
		last := ""
		for _, u := range order {
			if ctx.Err() != nil || rep.Users+rep.Failed >= opt.MaxUsers || opt.Now().Sub(start) >= opt.Budget {
				rep.Partial = true
				break
			}
			uctx, cancel := context.WithTimeout(ctx, opt.PerUser)
			r, err := mc.ConsolidateMemories(uctx, u, contracts.ConsolidateOpts{})
			cancel()
			last = u
			if err != nil {
				rep.Failed++
				opt.Logf("memory nightly: user %s: %v", u, err)
				continue
			}
			rep.Users++
			rep.Merged += r.Merged
			rep.Retired += r.Retired
			rep.Decayed += r.Decayed
		}
		j.mu.Lock()
		if rep.Partial {
			j.resume = last
		} else {
			j.resume = ""
		}
		j.mu.Unlock()
	}
	if rs, ok := j.st.(contracts.BotRuleStore); ok && ctx.Err() == nil {
		n, err := rs.PruneReviews(ctx, opt.Now().Add(-opt.ReviewKeep))
		if err != nil {
			opt.Logf("memory nightly: prune review log: %v", err)
		}
		rep.Reviews = n
	}
	opt.Logf("memory nightly: %d users (%d failed): merged %d, retired %d, decayed %d; pruned %d reviews; partial=%v",
		rep.Users, rep.Failed, rep.Merged, rep.Retired, rep.Decayed, rep.Reviews, rep.Partial)
	return rep
}
