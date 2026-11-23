package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synus/hub/internal/llm/pool"
)

// Silent provider failover for Auto runs.
//
// A provider that accepts the request and then says nothing (no response
// headers, or only SSE comments / empty deltas) would otherwise hold the run
// until the client's own stale detector gives up. For an Auto streaming request
// the proxy bounds the time to the first meaningful output (autoStaleAfter),
// aborts the attempt, records it as pool.Outcome.Stale (that model cools for
// 20 minutes, see pool.StaleCooldown) and moves on to the next Auto candidate,
// as long as nothing was committed to the client.

// Tunables (variables so tests can shrink them).
var (
	// autoStaleAfter is the longest one Auto attempt may take to its first
	// meaningful output.
	autoStaleAfter = 75 * time.Second
	// autoChainBudget caps the time spent on stale attempts across one request's
	// failover chain; the last attempt gets what is left of it.
	autoChainBudget = 180 * time.Second
	// autoMinAttempt is the shortest budget worth starting another attempt for.
	autoMinAttempt = 20 * time.Second
	// autoKeepAliveEvery is the interval of keep-alive events sent to a
	// streaming Auto client while the proxy is still waiting or failing over.
	autoKeepAliveEvery = 15 * time.Second
)

// staleGuard cancels an upstream attempt's context when it is not disarmed in time.
type staleGuard struct {
	fired    atomic.Bool
	tm       *time.Timer
	cancel   context.CancelFunc
	deadline time.Time
}

func newStaleGuard(parent context.Context, d time.Duration) (context.Context, *staleGuard) {
	ctx, cancel := context.WithCancel(parent)
	g := &staleGuard{cancel: cancel, deadline: time.Now().Add(d)}
	g.tm = time.AfterFunc(d, func() {
		g.fired.Store(true)
		cancel()
	})
	return ctx, g
}

// disarm stops the guard; false means it had already fired.
func (g *staleGuard) disarm() bool { return g.tm.Stop() }

func (g *staleGuard) release() {
	g.tm.Stop()
	g.cancel()
}

// staleFail is the failure of an attempt whose provider produced no output in time.
func staleFail(w http.ResponseWriter, fo *fwdOpts, wireName, model string, d time.Duration) *attemptFail {
	if model == "" {
		model = "unknown"
	}
	msg := fmt.Sprintf("the model provider did not respond (model %s produced no output within %ds); retry, or pick another model", model, int(d.Seconds()))
	return failOrWrite(w, fo, pool.Outcome{Failed: true, Stale: true}, func(w http.ResponseWriter) {
		llmErr(w, wireName, http.StatusGatewayTimeout, "upstream_timeout", msg)
	})
}

// bodyStreams reports whether the request asks for a streamed answer.
func bodyStreams(body []byte) bool {
	var in struct {
		Stream bool `json:"stream"`
	}
	_ = json.Unmarshal(body, &in)
	return in.Stream
}

// kaWriter keeps a streaming client's connection alive while the proxy has
// nothing to send yet. Every autoKeepAliveEvery without any output it commits
// a 200 event stream (once) and sends a keep-alive: an SSE comment for the
// OpenAI wire, the official ping event for Anthropic; both SDKs skip them.
// Once a keep-alive went out the status is fixed, so a later failure is turned
// into an in-stream error event (finish) instead of an HTTP error.
//
// The handler writes through its own private header map until it commits; the
// ping goroutine only touches the real one.
type kaWriter struct {
	under http.ResponseWriter
	wire  string
	hdr   http.Header
	done  chan struct{}

	mu      sync.Mutex
	handed  bool // the handler committed (headers or body)
	pinged  bool // a keep-alive went out: status 200 is final
	errCode int  // the handler tried to send an error status after a keep-alive
	errBuf  bytes.Buffer
}

func newKAWriter(w http.ResponseWriter, wireName string) *kaWriter {
	k := &kaWriter{under: w, wire: wireName, hdr: http.Header{}, done: make(chan struct{})}
	go k.loop()
	return k
}

func (k *kaWriter) Header() http.Header { return k.hdr }

func (k *kaWriter) commitHeaders() {
	dst := k.under.Header()
	for key, v := range k.hdr {
		dst[key] = v
	}
}

func (k *kaWriter) WriteHeader(code int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pinged {
		if code >= 400 {
			k.errCode = code
		}
		return
	}
	if !k.handed {
		k.handed = true
		k.commitHeaders()
	}
	k.under.WriteHeader(code)
}

func (k *kaWriter) Write(b []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.errCode != 0 {
		k.errBuf.Write(b)
		return len(b), nil
	}
	if !k.pinged && !k.handed {
		k.handed = true
		k.commitHeaders()
	}
	k.handed = true
	return k.under.Write(b)
}

func (k *kaWriter) Flush() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.errCode != 0 {
		return
	}
	if fl, ok := k.under.(http.Flusher); ok {
		fl.Flush()
	}
}

func (k *kaWriter) Unwrap() http.ResponseWriter { return k.under }

func (k *kaWriter) loop() {
	t := time.NewTicker(autoKeepAliveEvery)
	defer t.Stop()
	for {
		select {
		case <-k.done:
			return
		case <-t.C:
			k.mu.Lock()
			if k.handed {
				k.mu.Unlock()
				return
			}
			if !k.pinged {
				h := k.under.Header()
				h.Set("Content-Type", "text/event-stream")
				h.Set("Cache-Control", "no-cache")
				h.Set("X-Accel-Buffering", "no")
				k.under.WriteHeader(http.StatusOK)
				k.pinged = true
			}
			ping := ": ping\n\n"
			if k.wire == wireAnthropic {
				ping = "event: ping\ndata: {\"type\":\"ping\"}\n\n"
			}
			_, _ = k.under.Write([]byte(ping))
			if fl, ok := k.under.(http.Flusher); ok {
				fl.Flush()
			}
			k.mu.Unlock()
		}
	}
}

// finish stops the keep-alives and, when an error had to be sent after one,
// delivers it as the stream's final event.
func (k *kaWriter) finish() {
	select {
	case <-k.done:
		return
	default:
		close(k.done)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.errCode == 0 {
		return
	}
	msg := strings.TrimSpace(k.errBuf.String())
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(k.errBuf.Bytes(), &e) == nil && e.Error.Message != "" {
		msg = e.Error.Message
	}
	if msg == "" {
		msg = "the model provider failed"
	}
	var out string
	if k.wire == wireAnthropic {
		j, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "api_error", "message": msg}})
		out = "event: error\ndata: " + string(j) + "\n\n"
	} else {
		j, _ := json.Marshal(map[string]any{"error": map[string]any{"message": msg, "type": "upstream_error", "code": k.errCode}})
		out = "data: " + string(j) + "\n\ndata: [DONE]\n\n"
	}
	_, _ = k.under.Write([]byte(out))
	if fl, ok := k.under.(http.Flusher); ok {
		fl.Flush()
	}
}
