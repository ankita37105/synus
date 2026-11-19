package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

func smokeAgent(t *testing.T, runEvent string, toolsets bool) *hermes.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"status":"ok"}`)) })
	mux.HandleFunc("GET /health/detailed", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"pid":3,"gateway_state":"running"}`))
	})
	mux.HandleFunc("GET /v1/toolsets", func(w http.ResponseWriter, r *http.Request) {
		if !toolsets {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"name":"web","tools":["web_search"]}]}`))
	})
	mux.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"run_id":"r1"}`))
	})
	mux.HandleFunc("GET /v1/runs/r1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(map[string]any{"event": runEvent, "error": "No module named 'x'"})
		_, _ = w.Write([]byte("data: " + string(b) + "\n\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &hermes.Client{BaseURL: srv.URL, Key: func() string { return "k" }}
}

func TestAgentSmokeCommand(t *testing.T) {
	var out bytes.Buffer
	if code := agentSmoke(context.Background(), smokeAgent(t, "run.completed", true), time.Second, 0, false, true, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	var r map[string]string
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r["health"] != "ok" || r["smoke"] != "passed" {
		t.Fatalf("%v %s", err, out.String())
	}

	out.Reset()
	if code := agentSmoke(context.Background(), smokeAgent(t, "run.failed", true), time.Second, 0, false, false, &out); code != 1 ||
		!strings.Contains(out.String(), "smoke: failed") {
		t.Fatalf("exit %d: %s", code, out.String())
	}

	out.Reset()
	if code := agentSmoke(context.Background(), smokeAgent(t, "run.completed", false), time.Second, 0, false, false, &out); code != 1 ||
		!strings.Contains(out.String(), "health: failed") || strings.Contains(out.String(), "smoke:") {
		t.Fatalf("unhealthy agent must fail before the run: exit %d: %s", code, out.String())
	}
}
