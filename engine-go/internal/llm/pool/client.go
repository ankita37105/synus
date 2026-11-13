package pool

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/synus/hub/internal/llm"
)

// Builder returns the llm.Client for a member's key (for example
// hubkeys.Resolver.Client). The model it reports is ignored.
type Builder func(ctx context.Context, secretID string) (llm.Client, error)

// ErrRateLimited is the error text when every member is cooling down,
// throttled or already tried.
const rateLimitedMsg = "rate_limited: every model in the pool is busy, cooling down or rate limited; try again shortly"

// Client is an llm.Client that spreads calls over a pool. It fails over to the
// next member only while nothing has been delivered to the caller; once output
// started the error is returned as is (the caller's retry calls Stream again,
// which picks another member).
type Client struct {
	Pool  *Pool
	Build Builder
	// Sleep waits d (default: a context-aware timer). Tests inject a fake clock.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now is the clock for latency (default time.Now).
	Now func() time.Time
}

var _ llm.Client = (*Client)(nil)

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	return sleepCtx(ctx, d)
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func meaningful(d llm.Delta) bool { return d.Text != "" || d.Thinking != "" || len(d.ToolCalls) > 0 }

// Stream implements llm.Client. req.Model is replaced by the chosen member's model.
func (c *Client) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	p := c.Pool
	tried := map[string]bool{}
	var lastErr error
	attempts := 1 + p.RetryBudget
	if attempts < 1 {
		attempts = 1
	}
	waited := false
	for attempt := 0; attempt < attempts; {
		if err := ctx.Err(); err != nil {
			return llm.Message{}, llm.Usage{}, err
		}
		m, wait, ok := p.Pick(tried)
		if !ok {
			// Nothing usable now: wait a little for a cooldown or bucket, once.
			if wait > 0 && wait <= maxWait && !waited {
				waited = true
				if err := c.sleep(ctx, wait); err != nil {
					return llm.Message{}, llm.Usage{}, err
				}
				continue
			}
			if lastErr != nil {
				return llm.Message{}, llm.Usage{}, lastErr
			}
			return llm.Message{}, llm.Usage{}, &llm.Error{Status: http.StatusTooManyRequests, Message: rateLimitedMsg}
		}
		attempt++
		tried[m.Key()] = true

		client, err := c.Build(ctx, m.SecretID)
		if err != nil || client == nil {
			if err == nil {
				err = errors.New("no client")
			}
			lastErr = &llm.Error{Message: fmt.Sprintf("pool %s: model key %s is not usable: %v", p.Alias, m.SecretID, err)}
			// A key we cannot build is not worth cooling; it just is not tried again now.
			continue
		}
		end := p.H.Begin(m.Deployment)
		started := false
		var held []llm.Delta
		start := c.now()
		var first time.Duration
		r := req
		r.Model = m.Model
		msg, usage, err := client.Stream(ctx, r, func(d llm.Delta) error {
			if started {
				return onDelta(d)
			}
			if !meaningful(d) {
				held = append(held, d)
				return nil
			}
			started = true
			first = c.now().Sub(start)
			for _, h := range held {
				if err := onDelta(h); err != nil {
					return err
				}
			}
			held = nil
			return onDelta(d)
		})
		end()
		if err == nil {
			lat := first
			if lat == 0 {
				lat = c.now().Sub(start)
			}
			p.Report(m.Deployment, OutcomeOf(nil, lat, usage))
			for _, h := range held {
				if herr := onDelta(h); herr != nil {
					return msg, usage, herr
				}
			}
			return msg, usage, nil
		}
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return msg, usage, err
		}
		p.Report(m.Deployment, OutcomeOf(err, 0, usage))
		if started {
			return msg, usage, err // output reached the caller: no silent switch
		}
		lastErr = err
	}
	if lastErr != nil {
		return llm.Message{}, llm.Usage{}, lastErr
	}
	return llm.Message{}, llm.Usage{}, &llm.Error{Status: http.StatusTooManyRequests, Message: rateLimitedMsg}
}

// ListModels returns the pool's model ids (the alias is the model to use).
func (c *Client) ListModels(ctx context.Context) ([]string, error) { return c.Pool.Models(), nil }

// Tracked wraps an llm.Client so its outcomes feed health for dep (used for
// Auto and for fallback chains built outside a pool). Output that already
// started is never retried by Tracked; it only records.
type Tracked struct {
	llm.Client
	P   *Pool // supplies health settings (a bare Pool{H: h} works)
	Dep Deployment
}

// Track wraps c with health reporting against h.
func Track(c llm.Client, h *Health, dep Deployment) llm.Client {
	return &Tracked{Client: c, P: New(Config{}, h, nil), Dep: dep}
}

// Stream implements llm.Client.
func (t *Tracked) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	end := t.P.H.Begin(t.Dep)
	start := t.P.H.now()
	var first time.Duration
	msg, u, err := t.Client.Stream(ctx, req, func(d llm.Delta) error {
		if first == 0 && meaningful(d) {
			first = t.P.H.now().Sub(start)
		}
		return onDelta(d)
	})
	end()
	if err != nil && (errors.Is(err, context.Canceled) || ctx.Err() != nil) {
		return msg, u, err
	}
	lat := first
	if lat == 0 {
		lat = t.P.H.now().Sub(start)
	}
	t.P.Report(t.Dep, OutcomeOf(err, lat, u))
	return msg, u, err
}
