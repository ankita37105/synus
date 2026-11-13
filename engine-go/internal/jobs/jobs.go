// Package jobs runs the hub's background work: the SSH install queue
// (provision.Queue) and periodic housekeeping. With Postgres it runs on River;
// otherwise on in-process goroutines. Both modes share the same sweep logic.
package jobs

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/provision"
)

// Janitor is the slice of the store the periodic jobs need. Both the SQLite
// and Postgres stores implement it.
type Janitor interface {
	// MarkStaleNodesOffline sets online/updating nodes with last_seen before
	// the cutoff (or never seen) to offline.
	MarkStaleNodesOffline(ctx context.Context, before time.Time) (int64, error)
	// PurgeExpiredJoinTokens deletes join tokens that expired before the cutoff.
	PurgeExpiredJoinTokens(ctx context.Context, before time.Time) (int64, error)
}

// InstallJanitor is the optional part of the store that fails stuck installs
// (contracts.NodeStore.MarkStaleInstalls). A Janitor that also implements it gets
// the stale-install sweep with every stale-node sweep.
type InstallJanitor interface {
	MarkStaleInstalls(ctx context.Context, before time.Time, code string) ([]contracts.Node, error)
}

// StaleInstallCode is the install_error code of a node whose install stopped reporting.
const StaleInstallCode = "install_timeout"

// InstallMargin is added to the install timeout before an installing node with no
// report is declared stuck, so a job still inside its allowed time is never failed.
const InstallMargin = 10 * time.Minute

// Options tunes the runtime. Zero values pick the defaults noted per field.
type Options struct {
	MaxConcurrent int           // concurrent install jobs (default 4)
	JobTimeout    time.Duration // per install job (default 20m)
	StaleAfter    time.Duration // node considered stale after this silence (default 5m; agents report every 30s)
	StaleEvery    time.Duration // stale-node sweep period (default 1m)
	// InstallTimeout is the SSH installer session limit (provision.Config.InstallTimeout; default 45m).
	// Unless StaleInstallAfter is set, a node counts as stuck only InstallMargin past it.
	InstallTimeout    time.Duration
	StaleInstallAfter time.Duration // an installing/pending_host_confirm node with no activity this long becomes "error" (default InstallTimeout+10m = 55m)
	// OnStaleInstalls is called with the nodes the sweep flipped to error (e.g. to publish a node_status event).
	OnStaleInstalls func(ctx context.Context, nodes []contracts.Node)
	PurgeEvery      time.Duration // join-token purge period (default 1h)
	TokenGrace      time.Duration // keep expired join tokens this long (default 1h)
	Now             func() time.Time
}

func (o Options) withDefaults() Options {
	if o.MaxConcurrent <= 0 {
		o.MaxConcurrent = 4
	}
	if o.JobTimeout <= 0 {
		o.JobTimeout = 20 * time.Minute
	}
	if o.StaleAfter <= 0 {
		o.StaleAfter = 5 * time.Minute
	}
	if o.StaleEvery <= 0 {
		o.StaleEvery = time.Minute
	}
	if o.StaleInstallAfter <= 0 {
		if o.InstallTimeout <= 0 {
			o.InstallTimeout = provision.DefaultInstallTimeout
		}
		o.StaleInstallAfter = o.InstallTimeout + InstallMargin
	}
	if o.PurgeEvery <= 0 {
		o.PurgeEvery = time.Hour
	}
	if o.TokenGrace <= 0 {
		o.TokenGrace = time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// Runtime is a started job runner.
type Runtime struct {
	// Queue accepts provisioning install jobs.
	Queue provision.Queue
	// Mode is "river" or "local" (for logs).
	Mode string

	closeFn   func()
	closeOnce sync.Once
}

// Close stops the runner and waits for in-flight work. Safe to call twice.
func (r *Runtime) Close() {
	r.closeOnce.Do(func() {
		if r.closeFn != nil {
			r.closeFn()
		}
	})
}

// sweeper holds the housekeeping logic shared by both modes.
type sweeper struct {
	j   Janitor
	opt Options
}

func (s sweeper) staleNodes(ctx context.Context) (int64, error) {
	n, err := s.j.MarkStaleNodesOffline(ctx, s.opt.Now().Add(-s.opt.StaleAfter))
	if n > 0 {
		log.Printf("jobs: marked %d stale node(s) offline", n)
	}
	if ij, ok := s.j.(InstallJanitor); ok {
		stuck, ierr := ij.MarkStaleInstalls(ctx, s.opt.Now().Add(-s.opt.StaleInstallAfter), StaleInstallCode)
		if len(stuck) > 0 {
			log.Printf("jobs: marked %d stuck install(s) as error", len(stuck))
			if s.opt.OnStaleInstalls != nil {
				s.opt.OnStaleInstalls(ctx, stuck)
			}
		}
		n += int64(len(stuck))
		if err == nil {
			err = ierr
		}
	}
	return n, err
}

func (s sweeper) purgeTokens(ctx context.Context) (int64, error) {
	n, err := s.j.PurgeExpiredJoinTokens(ctx, s.opt.Now().Add(-s.opt.TokenGrace))
	if n > 0 {
		log.Printf("jobs: purged %d expired join token(s)", n)
	}
	return n, err
}

// NewLocal runs installs on an in-process goroutine queue and the periodic
// sweeps on tickers. j may be nil to disable the sweeps.
func NewLocal(j Janitor, opt Options) *Runtime {
	opt = opt.withDefaults()
	q := provision.NewGoQueue(opt.MaxConcurrent, opt.JobTimeout)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	if j != nil {
		sw := sweeper{j: j, opt: opt}
		wg.Add(2)
		go tick(ctx, &wg, opt.StaleEvery, "stale nodes", sw.staleNodes)
		go tick(ctx, &wg, opt.PurgeEvery, "join tokens", sw.purgeTokens)
	}
	return &Runtime{Queue: q, Mode: "local", closeFn: func() {
		cancel()
		wg.Wait()
		q.Close()
	}}
}

func tick(ctx context.Context, wg *sync.WaitGroup, every time.Duration, name string, fn func(context.Context) (int64, error)) {
	defer wg.Done()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := fn(ctx); err != nil && ctx.Err() == nil {
			log.Printf("jobs: sweep %s: %v", name, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
