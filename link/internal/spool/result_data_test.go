package spool

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestDoResultReturnsApplyData(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	c := &Client{Dir: dir, Poll: 10 * time.Millisecond}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-stop:
				return
			default:
			}
			_ = Process(dir, nil, func(j Job) Result {
				if j.Op != OpAgentConfig {
					return Result{Error: "unexpected op"}
				}
				return Result{OK: true, Data: json.RawMessage(`{"applied":["approvals.mode"]}`)}
			})
			time.Sleep(10 * time.Millisecond)
		}
	}()
	// Stop the worker and wait for it before TempDir cleanup, or it keeps
	// writing into the directory being removed.
	t.Cleanup(func() { close(stop); <-done })
	data, err := c.DoResult(context.Background(), Job{Op: OpAgentConfig, Args: json.RawMessage(`{"op":"get"}`)}, 3*time.Second)
	if err != nil || string(data) != `{"applied":["approvals.mode"]}` {
		t.Fatalf("data=%s err=%v", data, err)
	}
	if err := c.Do(context.Background(), Job{Op: OpAgentConfig}, 3*time.Second); err != nil {
		t.Fatal(err)
	}
}
