package hermes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStartRunHeadersAndControlBodies(t *testing.T) {
	type got struct {
		path, session, idem string
		body                map[string]any
	}
	var calls []got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		calls = append(calls, got{r.URL.Path, r.Header.Get("X-Hermes-Session-Key"), r.Header.Get("Idempotency-Key"), b})
		if r.URL.Path == "/v1/runs/run_1/steer" && b["input"] == "late" {
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":{"message":"not accepting","code":"run_not_accepting_steer"}}`))
			return
		}
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"run_id":"run_1","status":"started"}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Key: func() string { return "k" }}
	ctx := context.Background()
	if _, err := c.StartRun(ctx, RunRequest{Input: "x", SessionKey: "thread_1", IdempotencyKey: "task_1"}); err != nil {
		t.Fatal(err)
	}
	if calls[0].session != "thread_1" || calls[0].idem != "task_1" {
		t.Fatalf("%+v", calls[0])
	}
	if _, leaked := calls[0].body["SessionKey"]; leaked || calls[0].body["input"] != "x" {
		t.Fatalf("keys must travel as headers only: %v", calls[0].body)
	}
	// Invalid header values are left out instead of failing the run.
	if _, err := c.StartRun(ctx, RunRequest{Input: "x", SessionKey: "bad\nkey", IdempotencyKey: "has space"}); err != nil {
		t.Fatal(err)
	}
	if calls[1].session != "" || calls[1].idem != "" {
		t.Fatalf("%+v", calls[1])
	}

	if err := c.Steer(ctx, "run_1", "more", "m7"); err != nil || calls[2].path != "/v1/runs/run_1/steer" || calls[2].body["input"] != "more" || calls[2].body["message_id"] != "m7" {
		t.Fatalf("%v %+v", err, calls[2])
	}
	err := c.Steer(ctx, "run_1", "late", "")
	if ae, ok := err.(*APIError); !ok || ae.Status != 409 || ae.Code != "run_not_accepting_steer" {
		t.Fatalf("%v", err)
	}
	if err := c.ApproveGen(ctx, "run_1", "always", "p1", 4); err != nil {
		t.Fatal(err)
	}
	if b := calls[4].body; calls[4].path != "/v1/runs/run_1/approval" || b["choice"] != "always" || b["request_id"] != "p1" || b["execution_generation"] != float64(4) || len(b) != 3 {
		t.Fatalf("%+v", calls[4])
	}
	if err := c.Clarify(ctx, "run_1", "p2", 0, "green"); err != nil {
		t.Fatal(err)
	}
	if b := calls[5].body; calls[5].path != "/v1/runs/run_1/clarify" || b["answer"] != "green" || b["request_id"] != "p2" || b["execution_generation"] != float64(0) || len(b) != 3 {
		t.Fatalf("%+v", calls[5])
	}
	// Old Approve (no generation) still works and sends none.
	if err := c.Approve(ctx, "run_1", "once", ""); err != nil {
		t.Fatal(err)
	}
	if b := calls[6].body; len(b) != 1 || b["choice"] != "once" {
		t.Fatalf("%+v", calls[6])
	}
}
