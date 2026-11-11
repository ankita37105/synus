package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/synus/hub/internal/provision"
)

// installArgs is the River payload for an install job. It deliberately carries
// only an opaque reference: the real job holds SSH credentials in memory and
// those must never be written to the database.
type installArgs struct {
	Ref string `json:"ref"`
}

func (installArgs) Kind() string { return "provision_install" }

type sweepStaleArgs struct{}

func (sweepStaleArgs) Kind() string { return "sweep_stale_nodes" }

type purgeTokensArgs struct{}

func (purgeTokensArgs) Kind() string { return "purge_join_tokens" }

// riverQueue implements provision.Queue on River. Install jobs hold secrets in
// process memory, so each hub instance works its own River queue
// ("provision-<id>") and keeps the live jobs in a registry keyed by the opaque
// ref stored in the row. A row whose ref is unknown (the process restarted)
// is cancelled, never retried: MaxAttempts is 1.
type riverQueue struct {
	queueName string
	max       int
	timeout   time.Duration
	insert    func(ctx context.Context, ref, queue string) error

	mu   sync.Mutex
	jobs map[string]provision.Job
}

func newRiverQueue(queueName string, max int, timeout time.Duration, insert func(ctx context.Context, ref, queue string) error) *riverQueue {
	return &riverQueue{queueName: queueName, max: max, timeout: timeout, insert: insert, jobs: map[string]provision.Job{}}
}

// Enqueue registers j and inserts a River row. It fails with
// provision.ErrQueueFull when max installs are already pending or running.
func (q *riverQueue) Enqueue(j provision.Job) error {
	ref, err := randomRef()
	if err != nil {
		return err
	}
	q.mu.Lock()
	if len(q.jobs) >= q.max {
		q.mu.Unlock()
		return provision.ErrQueueFull
	}
	q.jobs[ref] = j
	q.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := q.insert(ctx, ref, q.queueName); err != nil {
		q.take(ref)
		return fmt.Errorf("jobs: enqueue %s: %w", j.Name(), err)
	}
	return nil
}

func (q *riverQueue) take(ref string) (provision.Job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[ref]
	delete(q.jobs, ref)
	return j, ok
}

// pending reports how many jobs are registered (queued or running).
func (q *riverQueue) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.jobs)
}

// run executes the job registered under ref. The registry slot is held until
// the job finishes so max bounds queued plus running installs.
func (q *riverQueue) run(ctx context.Context, ref string) error {
	q.mu.Lock()
	j, ok := q.jobs[ref]
	q.mu.Unlock()
	if !ok {
		return river.JobCancel(errors.New("install job is no longer in memory (hub restarted); retry the install"))
	}
	defer q.take(ref)
	if err := j.Run(ctx); err != nil {
		log.Printf("provision: job %s failed: %v", j.Name(), err)
		return err
	}
	return nil
}

func randomRef() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

type installWorker struct {
	river.WorkerDefaults[installArgs]
	q *riverQueue
}

func (w *installWorker) Work(ctx context.Context, job *river.Job[installArgs]) error {
	return w.q.run(ctx, job.Args.Ref)
}

func (w *installWorker) Timeout(*river.Job[installArgs]) time.Duration { return w.q.timeout }

type sweepStaleWorker struct {
	river.WorkerDefaults[sweepStaleArgs]
	sw sweeper
}

func (w *sweepStaleWorker) Work(ctx context.Context, _ *river.Job[sweepStaleArgs]) error {
	_, err := w.sw.staleNodes(ctx)
	return err
}

type purgeTokensWorker struct {
	river.WorkerDefaults[purgeTokensArgs]
	sw   sweeper
	pool *pgxpool.Pool
}

func (w *purgeTokensWorker) Work(ctx context.Context, _ *river.Job[purgeTokensArgs]) error {
	if _, err := w.sw.purgeTokens(ctx); err != nil {
		return err
	}
	// Install rows still "available" long after the install timeout belong to
	// a hub instance that died (its per-instance queue is never worked again).
	// They hold only an opaque ref; cancel them so they do not pile up.
	_, err := w.pool.Exec(ctx,
		`UPDATE river_job SET state = 'cancelled', finalized_at = now()
		 WHERE kind = $1 AND state IN ('available','retryable') AND created_at < now() - $2::interval`,
		installArgs{}.Kind(), fmt.Sprintf("%d seconds", int((2*w.sw.opt.JobTimeout).Seconds())))
	return err
}

// NewRiver starts a River client on pool (River's tables must already be
// migrated, see pg.MigrateRiver). Installs run with MaxAttempts=1 and the
// configured timeout; the stale-node and join-token sweeps run as River
// periodic jobs (leader-elected, so one replica enqueues them).
func NewRiver(ctx context.Context, pool *pgxpool.Pool, j Janitor, opt Options) (*Runtime, error) {
	opt = opt.withDefaults()
	var id [4]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	queueName := "provision-" + hex.EncodeToString(id[:])

	var client *river.Client[pgx.Tx]
	q := newRiverQueue(queueName, opt.MaxConcurrent, opt.JobTimeout, func(ctx context.Context, ref, queue string) error {
		_, err := client.Insert(ctx, installArgs{Ref: ref}, &river.InsertOpts{Queue: queue, MaxAttempts: 1})
		return err
	})

	workers := river.NewWorkers()
	river.AddWorker(workers, &installWorker{q: q})
	cfg := &river.Config{
		Queues: map[string]river.QueueConfig{
			river.QueueDefault: {MaxWorkers: 2},
			queueName:          {MaxWorkers: opt.MaxConcurrent},
		},
		Workers:    workers,
		JobTimeout: -1, // the install worker's Timeout() decides
		Logger:     slog.Default(),
	}
	if j != nil {
		sw := sweeper{j: j, opt: opt}
		river.AddWorker(workers, &sweepStaleWorker{sw: sw})
		river.AddWorker(workers, &purgeTokensWorker{sw: sw, pool: pool})
		cfg.PeriodicJobs = []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(opt.StaleEvery),
				func() (river.JobArgs, *river.InsertOpts) {
					return sweepStaleArgs{}, &river.InsertOpts{MaxAttempts: 1}
				}, &river.PeriodicJobOpts{RunOnStart: true}),
			river.NewPeriodicJob(river.PeriodicInterval(opt.PurgeEvery),
				func() (river.JobArgs, *river.InsertOpts) {
					return purgeTokensArgs{}, &river.InsertOpts{MaxAttempts: 1}
				}, &river.PeriodicJobOpts{RunOnStart: true}),
		}
	}
	var err error
	client, err = river.NewClient(riverpgxv5.New(pool), cfg)
	if err != nil {
		return nil, fmt.Errorf("jobs: river client: %w", err)
	}
	if err := client.Start(ctx); err != nil {
		return nil, fmt.Errorf("jobs: river start: %w", err)
	}
	return &Runtime{Queue: q, Mode: "river", closeFn: func() {
		// Give running installs a moment, then cancel them.
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.Stop(sctx); err != nil {
			cctx, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel2()
			_ = client.StopAndCancel(cctx)
		}
	}}, nil
}
