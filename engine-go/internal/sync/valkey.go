package sync

import (
	"context"
	"log"
	stdsync "sync"
	"time"

	"github.com/valkey-io/valkey-go"
)

// ChannelPrefix namespaces the per-user pub/sub channels.
const ChannelPrefix = "synus:sync:"

// ValkeyBus is a Bus on Valkey (or Redis) pub/sub, one channel per user. It is
// fire-and-forget: a replica that is disconnected misses events, and its
// clients replay from the store on reconnect.
//
// All subscriptions share ONE dedicated connection that is SUBSCRIBEd and
// UNSUBSCRIBEd dynamically as users come and go (a plain Client.Receive would
// leave the server-side subscription behind after its context ends). If the
// connection drops, it is re-established and every live channel is
// re-subscribed.
type ValkeyBus struct {
	c valkey.Client

	mu       stdsync.Mutex                   // guards handlers, nextID, started, stop, done; never held across I/O
	handlers map[string]map[int]func([]byte) // channel -> subscription id -> fn
	nextID   int
	started  bool
	stop     context.CancelFunc
	done     chan struct{}

	// connMu serialises commands on dc and guards it. The reader goroutine only
	// takes mu (in dispatch), so waiting for a reply under connMu cannot deadlock.
	connMu stdsync.Mutex
	dc     valkey.DedicatedClient // current subscriber connection; nil while down
}

// NewValkeyBus wraps an existing client; the caller owns closing it, after
// calling Close on the bus.
func NewValkeyBus(c valkey.Client) *ValkeyBus {
	return &ValkeyBus{c: c, handlers: map[string]map[int]func([]byte){}}
}

func channel(userID string) string { return ChannelPrefix + userID }

// Publish implements Bus.
func (b *ValkeyBus) Publish(ctx context.Context, userID string, payload []byte) error {
	return b.c.Do(ctx, b.c.B().Publish().Channel(channel(userID)).Message(string(payload)).Build()).Error()
}

// Subscribe implements Bus. It blocks until ctx ends, then unsubscribes.
func (b *ValkeyBus) Subscribe(ctx context.Context, userID string, fn func(payload []byte)) error {
	ch := channel(userID)
	b.mu.Lock()
	b.startLocked()
	id := b.nextID
	b.nextID++
	hs := b.handlers[ch]
	first := hs == nil
	if first {
		hs = map[int]func([]byte){}
		b.handlers[ch] = hs
	}
	hs[id] = fn
	b.mu.Unlock()
	if first {
		b.connMu.Lock()
		if b.dc != nil {
			// A failure means the connection is dying; the manager re-subscribes
			// every handler channel when it reconnects.
			_ = b.dc.Do(ctx, b.dc.B().Subscribe().Channel(ch).Build()).Error()
		}
		b.connMu.Unlock()
	}

	<-ctx.Done()

	b.mu.Lock()
	delete(b.handlers[ch], id)
	empty := len(b.handlers[ch]) == 0
	if empty {
		delete(b.handlers, ch)
	}
	b.mu.Unlock()
	if empty {
		b.connMu.Lock()
		if b.dc != nil {
			uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = b.dc.Do(uctx, b.dc.B().Unsubscribe().Channel(ch).Build()).Error()
			cancel()
		}
		b.connMu.Unlock()
	}
	return nil
}

// Close stops the subscriber connection. Publish keeps working.
func (b *ValkeyBus) Close() {
	b.mu.Lock()
	stop, done := b.stop, b.done
	b.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
}

func (b *ValkeyBus) startLocked() {
	if b.started {
		return
	}
	b.started = true
	ctx, cancel := context.WithCancel(context.Background())
	b.stop = cancel
	b.done = make(chan struct{})
	go b.manage(ctx)
}

// manage owns the dedicated subscriber connection and its reconnects.
func (b *ValkeyBus) manage(ctx context.Context) {
	defer close(b.done)
	backoff := 100 * time.Millisecond
	for ctx.Err() == nil {
		connected := time.Now()
		err := b.runConn(ctx)
		if ctx.Err() != nil {
			return
		}
		log.Printf("sync: valkey subscriber connection lost: %v (reconnecting)", err)
		if time.Since(connected) > 30*time.Second {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (b *ValkeyBus) runConn(ctx context.Context) error {
	dc, release := b.c.Dedicate()
	defer release()
	disconnected := dc.SetPubSubHooks(valkey.PubSubHooks{
		OnMessage: b.dispatch,
	})

	b.connMu.Lock()
	b.mu.Lock()
	chans := make([]string, 0, len(b.handlers))
	for ch := range b.handlers {
		chans = append(chans, ch)
	}
	b.mu.Unlock()
	var err error
	if len(chans) > 0 {
		err = dc.Do(ctx, dc.B().Subscribe().Channel(chans...).Build()).Error()
	}
	if err == nil {
		b.dc = dc
	}
	b.connMu.Unlock()
	if err != nil {
		return err
	}
	defer func() {
		b.connMu.Lock()
		b.dc = nil
		b.connMu.Unlock()
	}()

	select {
	case <-ctx.Done():
		dc.Close()
		return ctx.Err()
	case err := <-disconnected:
		return err
	}
}

// dispatch runs on the connection's reader goroutine; handlers must not block.
func (b *ValkeyBus) dispatch(m valkey.PubSubMessage) {
	b.mu.Lock()
	hs := b.handlers[m.Channel]
	fns := make([]func([]byte), 0, len(hs))
	for _, fn := range hs {
		fns = append(fns, fn)
	}
	b.mu.Unlock()
	payload := []byte(m.Message)
	for _, fn := range fns {
		fn(payload)
	}
}
