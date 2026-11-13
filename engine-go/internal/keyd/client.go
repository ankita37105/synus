package keyd

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Client talks to a keyd over a unix socket (or the tcp+token fallback) with a
// small connection pool. It implements Caller.
type Client struct {
	network, addr, token string
	idle                 chan net.Conn
	seq                  atomic.Uint64

	// Attempts / Backoff are the per-call retry policy for transport failures
	// (KEYD.md: 3 tries, 200 ms apart). Tests may shorten them.
	Attempts int
	Backoff  time.Duration

	mu     sync.Mutex
	closed bool
}

const poolSize = 8

// Dial creates a Client for endpoint ("unix:/path" or "tcp:host:port#token").
// It does not connect yet.
func Dial(endpoint string) (*Client, error) {
	n, a, t, err := splitEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	return &Client{network: n, addr: a, token: t, idle: make(chan net.Conn, poolSize), Attempts: 3, Backoff: 200 * time.Millisecond}, nil
}

// Close closes pooled connections.
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	for {
		select {
		case cn := <-c.idle:
			_ = cn.Close()
		default:
			return
		}
	}
}

func (c *Client) get(ctx context.Context) (net.Conn, error) {
	select {
	case cn := <-c.idle:
		return cn, nil
	default:
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	cn, err := d.DialContext(ctx, c.network, c.addr)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		if err := c.roundTrip(cn, Request{V: ProtocolVersion, ID: "auth", Op: OpAuth, Args: mustJSON(map[string]string{"token": c.token})}, nil); err != nil {
			_ = cn.Close()
			return nil, err
		}
	}
	return cn, nil
}

func (c *Client) put(cn net.Conn) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		_ = cn.Close()
		return
	}
	select {
	case c.idle <- cn:
	default:
		_ = cn.Close()
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// transportError marks failures worth retrying (no protocol answer received).
type transportError struct{ err error }

func (e transportError) Error() string { return e.err.Error() }
func (e transportError) Unwrap() error { return e.err }

func (c *Client) roundTrip(cn net.Conn, req Request, result any) error {
	_ = cn.SetDeadline(time.Now().Add(95 * time.Second))
	if err := WriteFrame(cn, req); err != nil {
		return transportError{err}
	}
	var resp Response
	if err := ReadFrame(cn, &resp); err != nil {
		return transportError{err}
	}
	return decodeResponse(resp, result)
}

// Call implements Caller. Protocol errors are returned as *Error; an
// unreachable keyd becomes an *Error with code "unavailable".
func (c *Client) Call(ctx context.Context, op, userID string, args, result any) error {
	var raw json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		raw = b
	}
	attempts := c.Attempts
	if attempts < 1 {
		attempts = 1
	}
	var last error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return errf(CodeUnavailable, "keyd call cancelled")
			case <-time.After(c.Backoff):
			}
		}
		cn, err := c.get(ctx)
		if err != nil {
			last = err
			var pe *Error
			if errors.As(err, &pe) {
				return pe
			}
			continue
		}
		req := Request{V: ProtocolVersion, ID: strconv.FormatUint(c.seq.Add(1), 10), Op: op, UserID: userID, Args: raw}
		err = c.roundTrip(cn, req, result)
		var te transportError
		if errors.As(err, &te) {
			_ = cn.Close()
			last = err
			continue
		}
		c.put(cn)
		return err
	}
	return errf(CodeUnavailable, "keyd is not reachable: %v", last)
}
