package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

// A server without a model (readiness "model" degraded) or with a rejected provider key
// must exit 0: the installer would otherwise roll back a healthy agent.
func TestAgentSmokeCommandSkipsWithoutModel(t *testing.T) {
	cases := map[string]struct {
		model    string // readiness.checks.model.status
		runError string // run.failed error ("" = no run expected)
	}{
		"no model configured":  {model: "degraded"},
		"provider key missing": {model: "ok", runError: "Provider 'openrouter' is set but no API key was found"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			runs := 0
			mux := http.NewServeMux()
			mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"status":"ok"}`)) })
			mux.HandleFunc("GET /health/detailed", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"pid": 3, "gateway_state": "running",
					"readiness": map[string]any{"checks": map[string]any{"model": map[string]any{"status": c.model}}}})
			})
			mux.HandleFunc("GET /v1/toolsets", func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"data":[{"name":"web","tools":["web_search"]}]}`))
			})
			mux.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, r *http.Request) {
				runs++
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"run_id":"r1"}`))
			})
			mux.HandleFunc("GET /v1/runs/r1/events", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				b, _ := json.Marshal(map[string]any{"event": "run.failed", "error": c.runError})
				_, _ = w.Write([]byte("data: " + string(b) + "\n\n"))
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			cl := &hermes.Client{BaseURL: srv.URL, Key: func() string { return "k" }}

			var out bytes.Buffer
			if code := agentSmoke(context.Background(), cl, time.Second, 0, false, true, &out); code != 0 {
				t.Fatalf("exit %d: %s", code, out.String())
			}
			var r map[string]string
			if err := json.Unmarshal(out.Bytes(), &r); err != nil || r["health"] != "ok" || r["smoke"] != "skipped" {
				t.Fatalf("%v %s", err, out.String())
			}
			if c.runError == "" && runs != 0 {
				t.Fatalf("no model: the run must not start (%d runs)", runs)
			}
		})
	}
}
