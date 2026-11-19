package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSubagentRoutes(t *testing.T) {
	var got []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		m := map[string]any{}
		_ = json.Unmarshal(b, &m)
		bodies = append(bodies, m)
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/runs/r1/subagents":
			if r.Method == "GET" {
				_, _ = w.Write([]byte(`{"subagents":[{"subagent_id":"sa1","goal":"g","status":"running","accepting_steer":true,"started_at":1700000000.5}],"all_paused":true}`))
				return
			}
			w.WriteHeader(202)
			_, _ = w.Write([]byte(`{"subagent_id":"sa2","goal":"g2","model":"m","role":"leaf","name":"N"}`))
		case "/v1/runs/r1/subagents/sa1/steer":
			_, _ = w.Write([]byte(`{"status":"rejected"}`))
		case "/v1/runs/r1/subagents/sa1/pause", "/v1/runs/r1/subagents/pause-all":
			w.WriteHeader(202)
		case "/v1/runs/r1/subagents/done1/stop":
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"code":"agent_finished","message":"finished"}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"message":"nope","code":"subagent_not_found"}}`))
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Key: func() string { return "k" }}
	ctx := context.Background()

	l, err := c.ListSubagents(ctx, "r1")
	if err != nil || len(l.Subagents) != 1 || !l.AllPaused || l.Subagents[0].AcceptingSteer == nil || !*l.Subagents[0].AcceptingSteer {
		t.Fatalf("list %+v %v", l, err)
	}
	rep, err := c.SpawnSubagent(ctx, "r1", SpawnSubagentRequest{Goal: "g2", RetryOf: "sa1"})
	if err != nil || rep.SubagentID != "sa2" || rep.Name != "N" {
		t.Fatalf("spawn %+v %v", rep, err)
	}
	if bodies[1]["retry_of"] != "sa1" || bodies[1]["goal"] != "g2" {
		t.Fatalf("spawn body %v", bodies[1])
	}
	if st, err := c.SteerSubagent(ctx, "r1", "sa1", "hi"); err != nil || st != "rejected" || bodies[2]["input"] != "hi" {
		t.Fatalf("steer %q %v %v", st, err, bodies[2])
	}
	if err := c.SubagentControl(ctx, "r1", "sa1", "pause"); err != nil {
		t.Fatal(err)
	}
	if err := c.SubagentControl(ctx, "r1", "sa1", "explode"); err == nil {
		t.Fatal("unknown verb accepted")
	}
	if err := c.SubagentsAll(ctx, "r1", "pause-all"); err != nil {
		t.Fatal(err)
	}
	var ae *APIError
	err = c.SubagentControl(ctx, "r1", "done1", "stop")
	if !errors.As(err, &ae) || ae.Status != 409 || ae.Code != "agent_finished" {
		t.Fatalf("flat 409 code not parsed: %v", err)
	}
	err = c.SubagentControl(ctx, "r1", "zz", "resume")
	if !errors.As(err, &ae) || ae.Status != 404 || ae.Code != "subagent_not_found" {
		t.Fatalf("envelope 404: %v", err)
	}
}

func TestProbeSubagents(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"routes present, unknown run", 404, `{"error":{"message":"Run not found","code":"run_not_found"}}`, true},
		{"routes present, flat code", 409, `{"code":"not_running"}`, true},
		{"old agent", 404, `404: Not Found`, false},
		{"method not allowed", 405, `405: Method Not Allowed`, false},
		{"not implemented", 501, `{"error":{"message":"x","code":"not_implemented"}}`, false},
		{"empty list", 200, `{"subagents":[]}`, true},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		c := &Client{BaseURL: srv.URL}
		if got := c.ProbeSubagents(context.Background()); got != tc.want {
			t.Errorf("%s: probe = %v, want %v", tc.name, got, tc.want)
		}
		srv.Close()
	}
	// Agent down: no capability.
	c := &Client{BaseURL: "http://127.0.0.1:1"}
	if c.ProbeSubagents(context.Background()) {
		t.Error("probe true with no agent")
	}
}
