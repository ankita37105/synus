package sync

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/valkey-io/valkey-go"

	"github.com/synus/hub/internal/contracts"
)

func newTestValkey(t *testing.T, mr *miniredis.Miniredis) valkey.Client {
	t.Helper()
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:  []string{mr.Addr()},
		DisableCache: true,
		AlwaysRESP2:  true, // miniredis speaks RESP2
	})
	if err != nil {
		t.Fatalf("valkey client: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func testClient(user string) *client {
	return &client{userID: user, send: make(chan contracts.SyncEvent, 8), cancel: func() {}}
}

func recv(t *testing.T, c *client, want int64) {
	t.Helper()
	select {
	case e := <-c.send:
		if e.SeqID != want {
			t.Fatalf("got seq %d, want %d", e.SeqID, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for seq %d", want)
	}
}

func noRecv(t *testing.T, c *client) {
	t.Helper()
	select {
	case e := <-c.send:
		t.Fatalf("unexpected event seq %d", e.SeqID)
	case <-time.After(200 * time.Millisecond):
	}
}

// waitSubscribed blocks until miniredis sees a subscriber on the user's channel.
func waitSubscribed(t *testing.T, mr *miniredis.Miniredis, user string, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if mr.PubSubNumSub(ChannelPrefix + user)[ChannelPrefix+user] == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("channel for %s never reached %d subscribers", user, want)
}

func TestValkeyBusCrossReplicaFanout(t *testing.T) {
	mr := miniredis.RunT(t)
	bus := NewValkeyBus(newTestValkey(t, mr))
	h1 := New(WithBus(bus))
	h2 := New(WithBus(NewValkeyBus(newTestValkey(t, mr))))
	defer h1.Close()
	defer h2.Close()

	c1, c2, other := testClient("alice"), testClient("alice"), testClient("bob")
	h1.add(c1)
	h2.add(c2)
	h2.add(other)
	waitSubscribed(t, mr, "alice", 2)
	waitSubscribed(t, mr, "bob", 1)

	h1.Publish("alice", contracts.SyncEvent{SeqID: 7, Kind: "message", Payload: []byte(`{"x":1}`)})

	recv(t, c1, 7) // local delivery
	recv(t, c2, 7) // via valkey on the other replica
	noRecv(t, c1)  // own bus echo must be ignored (no duplicate)
	noRecv(t, other)

	// Payload survives the round trip byte for byte.
	h2.Publish("alice", contracts.SyncEvent{SeqID: 8, Payload: []byte(`{"y":"z"}`)})
	select {
	case e := <-c1.send:
		if e.SeqID != 8 || string(e.Payload) != `{"y":"z"}` {
			t.Fatalf("round trip mismatch: %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out")
	}
	recv(t, c2, 8)
}

func TestValkeyBusUnsubscribesWhenLastClientLeaves(t *testing.T) {
	mr := miniredis.RunT(t)
	h := New(WithBus(NewValkeyBus(newTestValkey(t, mr))))
	defer h.Close()

	c := testClient("carol")
	h.add(c)
	waitSubscribed(t, mr, "carol", 1)
	h.remove(c)
	waitSubscribed(t, mr, "carol", 0)
}

func TestHubWithoutBusIsInProcess(t *testing.T) {
	h := New()
	c := testClient("u")
	h.add(c)
	h.Publish("u", contracts.SyncEvent{SeqID: 1})
	recv(t, c, 1)
	h.Close() // no-op, must not panic
	h.Close()
}

type failBus struct{ pubs chan struct{} }

func (f failBus) Publish(context.Context, string, []byte) error {
	select {
	case f.pubs <- struct{}{}:
	default:
	}
	return context.DeadlineExceeded
}
func (failBus) Subscribe(ctx context.Context, _ string, _ func([]byte)) error {
	<-ctx.Done()
	return ctx.Err()
}

// A failing bus must never block or break local delivery.
func TestBusFailureKeepsLocalDelivery(t *testing.T) {
	fb := failBus{pubs: make(chan struct{}, 1)}
	h := New(WithBus(fb))
	defer h.Close()
	c := testClient("u")
	h.add(c)
	h.Publish("u", contracts.SyncEvent{SeqID: 5})
	recv(t, c, 5)
	select {
	case <-fb.pubs:
	case <-time.After(2 * time.Second):
		t.Fatal("bus publish never attempted")
	}
}

// If Valkey restarts, the subscriber connection must come back and
// re-subscribe the live channels.
func TestValkeyBusResubscribesAfterRestart(t *testing.T) {
	mr := miniredis.RunT(t)
	h1 := New(WithBus(NewValkeyBus(newTestValkey(t, mr))))
	h2 := New(WithBus(NewValkeyBus(newTestValkey(t, mr))))
	defer h1.Close()
	defer h2.Close()
	c2 := testClient("dave")
	h2.add(c2)
	waitSubscribed(t, mr, "dave", 1)

	mr.Close()
	if err := mr.Restart(); err != nil {
		t.Fatal(err)
	}
	waitSubscribed(t, mr, "dave", 1)

	// The publisher side reconnects on its own; retry until it gets through.
	deadline := time.Now().Add(15 * time.Second)
	for seq := int64(1); ; seq++ {
		h1.Publish("dave", contracts.SyncEvent{SeqID: seq})
		select {
		case e := <-c2.send:
			if e.SeqID == 0 {
				t.Fatal("bad event")
			}
			return
		case <-time.After(300 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("no event delivered after valkey restart")
		}
	}
}
