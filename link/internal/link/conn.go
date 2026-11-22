package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/synus/link/internal/sysinfo"
)

// Client keeps one authenticated websocket to the hub alive.
type Client struct {
	URL   string // wss://hub/api/node/link
	Token string // node token (never logged)
	Log   *slog.Logger
	H     *Handler

	Backoff        *Backoff
	HeartbeatEvery time.Duration
	// After is time.After; tests replace it to avoid real sleeps.
	After func(time.Duration) <-chan time.Time
	// Sample reports host resources for hello and heartbeats.
	Sample func() sysinfo.Resources
	// HTTP is used for the websocket handshake (redirect policy: see package httpx).
	HTTP *http.Client
	// ScheduleEvery is the agent schedule poll interval (default 60s).
	ScheduleEvery time.Duration
	// OnConnected runs after every successful hello (the link self-update health signal).
	OnConnected func()
}

// session is one live websocket connection; it implements Sender.
type session struct {
	conn *websocket.Conn
	wmu  sync.Mutex
}

// Send marshals data into a frame and writes it.
func (s *session) Send(typ string, data any) error {
	return s.SendFrame(Frame{ID: NewID(), Type: typ}, data)
}

// SendFrame writes a frame with the given id/type and a marshalled payload.
func (s *session) SendFrame(f Frame, data any) error {
	if data == nil {
		data = struct{}{}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	f.Data = raw
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.conn.Write(ctx, websocket.MessageText, b)
}

// Run connects, serves frames and reconnects with jittered exponential backoff
// until ctx is cancelled. It only returns ctx.Err()-style nil on shutdown.
func (c *Client) Run(ctx context.Context) error {
	if c.Backoff == nil {
		c.Backoff = DefaultBackoff()
	}
	after := c.After
	if after == nil {
		after = time.After
	}
	attempt := 0
	for ctx.Err() == nil {
		start := time.Now()
		err := c.runOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(start) > 30*time.Second {
			attempt = 0
		}
		d := c.Backoff.Delay(attempt)
		attempt++
		c.Log.Warn("hub connection lost; will reconnect", "error", errString(err), "retry_in", d.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return nil
		case <-after(d):
		}
	}
	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (c *Client) runOnce(ctx context.Context) error {
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+c.Token)
	dctx, dcancel := context.WithTimeout(ctx, 20*time.Second)
	conn, resp, err := websocket.Dial(dctx, c.URL, &websocket.DialOptions{HTTPHeader: hdr, HTTPClient: c.HTTP})
	dcancel()
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return fmt.Errorf("hub refused the node token (%d); the node may have been removed", resp.StatusCode)
		}
		return fmt.Errorf("dial hub: %w", err)
	}
	conn.SetReadLimit(16 << 20)
	defer conn.CloseNow()

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sess := &session{conn: conn}
	if c.H.ResourcesFn == nil {
		c.H.ResourcesFn = func() any { return c.sample() }
	}
	c.H.SetSession(sess)
	defer c.H.SetSession(nil)
	hello := c.H.HelloData()
	hello["resources"] = c.sample()
	if err := sess.Send(TypeHello, hello); err != nil {
		return fmt.Errorf("send hello: %w", err)
	}
	c.Log.Info("connected to hub")
	if c.OnConnected != nil {
		c.OnConnected()
	}
	c.H.FlushPending()

	hb := c.HeartbeatEvery
	if hb <= 0 {
		hb = 30 * time.Second
	}
	go c.heartbeat(sctx, sess, hb)
	go c.schedules(sctx)

	for {
		_, data, err := conn.Read(sctx)
		if err != nil {
			if ctx.Err() != nil {
				_ = conn.Close(websocket.StatusNormalClosure, "shutting down")
				return nil
			}
			return fmt.Errorf("read: %w", err)
		}
		var f Frame
		if err := json.Unmarshal(data, &f); err != nil {
			c.Log.Warn("ignoring malformed frame", "error", err)
			continue
		}
		c.H.Dispatch(f)
	}
}

// resourcesPayload is hello.resources and the resources frame: host resources plus
// the agent's health (agent_ok, agent_pid, agent_error).
type resourcesPayload struct {
	sysinfo.Resources
	AgentHealth
	// Capacity is the server's run and helper load (contract 6.1); the hub schedules by it.
	// It is h.Capacity(): {max_runs, running, queued, max_helpers, helpers_running}.
	Capacity *Capacity `json:"capacity,omitempty"`
}

// helpersRunning counts the helpers of this link's tasks that are working or waiting on a tool
// (queued and paused helpers hold no agent slot).
func (h *Handler) helpersRunning() int {
	h.mu.Lock()
	tasks := make([]*taskState, 0, len(h.tasks))
	for _, t := range h.tasks {
		tasks = append(tasks, t)
	}
	h.mu.Unlock()
	n := 0
	for _, t := range tasks {
		v, ok := agentBooks.Load(t)
		if !ok {
			continue
		}
		b := v.(*agentBook)
		b.mu.Lock()
		for _, e := range b.agents {
			if e.a.Status == agentRunning || e.a.Status == agentWaiting {
				n++
			}
		}
		b.mu.Unlock()
	}
	return n
}

func (c *Client) sample() resourcesPayload {
	var p resourcesPayload
	if c.Sample != nil {
		p.Resources = c.Sample()
	}
	if c.H != nil {
		p.AgentHealth = c.H.agentHealth()
		capa := c.H.Capacity()
		p.Capacity = &capa
	}
	return p
}

// schedules reports the agent's cron jobs right after hello, then whenever they change.
func (c *Client) schedules(ctx context.Context) {
	c.H.ReportSchedules(true)
	every := c.ScheduleEvery
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.H.ReportSchedules(false)
		}
	}
}

func (c *Client) heartbeat(ctx context.Context, s *session, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.conn.Ping(pctx)
		cancel()
		if err == nil {
			err = s.Send(TypeResources, c.sample())
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			c.Log.Warn("heartbeat failed; dropping connection", "error", err)
			_ = s.conn.CloseNow()
			return
		}
	}
}
