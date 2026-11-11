package provision

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// Job is one unit of background work. A durable queue (River/Postgres) can
// replace GoQueue later by implementing Queue; jobs only need Name and Run.
type Job interface {
	Name() string
	Run(ctx context.Context) error
}

// Queue schedules jobs.
type Queue interface {
	Enqueue(j Job) error
}

// ErrQueueFull is returned when no worker slot is free.
var ErrQueueFull = errors.New("provision: too many installs in progress")

// GoQueue runs jobs in goroutines with bounded concurrency and a per-job timeout.
type GoQueue struct {
	sem     chan struct{}
	timeout time.Duration
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewGoQueue returns a queue allowing maxConcurrent jobs, each limited to timeout.
func NewGoQueue(maxConcurrent int, timeout time.Duration) *GoQueue {
	if maxConcurrent <= 0 {
		maxConcurrent = 4
	}
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &GoQueue{sem: make(chan struct{}, maxConcurrent), timeout: timeout, ctx: ctx, cancel: cancel}
}

// Enqueue starts j now or fails with ErrQueueFull.
func (q *GoQueue) Enqueue(j Job) error {
	select {
	case q.sem <- struct{}{}:
	default:
		return ErrQueueFull
	}
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		defer func() { <-q.sem }()
		ctx, cancel := context.WithTimeout(q.ctx, q.timeout)
		defer cancel()
		if err := j.Run(ctx); err != nil {
			log.Printf("provision: job %s failed: %v", j.Name(), err)
		}
	}()
	return nil
}

// Close cancels running jobs and waits for them.
func (q *GoQueue) Close() {
	q.cancel()
	q.wg.Wait()
}
