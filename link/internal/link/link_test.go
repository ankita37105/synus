package link

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestHelloAndHeartbeatAuth(t *testing.T) {
	e := newEnv(t)
	e.c.HeartbeatEvery = 50 * time.Millisecond
	e.start(t)
	if got := <-e.hub.auths; got != "Bearer "+testNodeToken {
		t.Fatal(got)
	}
	seen := e.hub.waitFor(t, "hello then resources", func(f Frame) bool { return f.Type == TypeResources })
	if seen[0].Type != TypeHello {
		t.Fatalf("first frame must be hello, got %s", seen[0].Type)
	}
	var hello struct {
		NodeID       string `json:"node_id"`
		AgentVersion string `json:"agent_version"`
		Resources    struct {
			CPU float64 `json:"cpu_pct"`
		} `json:"resources"`
	}
	_ = json.Unmarshal(seen[0].Data, &hello)
	if hello.NodeID != "node-1" || hello.AgentVersion != "1.2.3" || hello.Resources.CPU != 1.5 {
		t.Fatalf("%+v", hello)
	}
}

func TestPingPong(t *testing.T) {
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypePing, struct{}{})
	e.hub.waitFor(t, "pong", func(f Frame) bool { return f.Type == TypePong })
}

func TestReconnectsWithBackoff(t *testing.T) {
	e := newEnv(t)
	e.hub.dropFirst = true
	e.c.Backoff = &Backoff{Min: 2 * time.Second, Max: 8 * time.Second, Rand: func() float64 { return 0 }}
	e.start(t) // returns the second (kept) connection
	select {
	case d := <-e.after:
		if d != time.Second { // ceiling 2s, equal jitter with r=0 -> 1s
			t.Fatalf("first backoff %v", d)
		}
	default:
		t.Fatal("client reconnected without consulting backoff")
	}
	e.hub.waitFor(t, "hello after reconnect", func(f Frame) bool { return f.Type == TypeHello })
}

func TestBadTokenKeepsRetrying(t *testing.T) {
	e := newEnv(t)
	e.c.Token = "wrong"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.c.Run(ctx); close(done) }()
	for i := 0; i < 3; i++ {
		select {
		case <-e.after:
		case <-time.After(5 * time.Second):
			t.Fatal("no retry")
		}
	}
	cancel()
	<-done
	if !strings.Contains(e.logs.String(), "refused the node token") {
		t.Fatalf("expected a clear auth error in logs:\n%s", e.logs.String())
	}
}
