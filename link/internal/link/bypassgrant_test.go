package link

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

// grantAgent is a minimal /v1/runs server recording each start body and the grant dir contents
// while the call is in flight.
func grantAgent(t *testing.T, dir string, block chan struct{}) (*hermes.Client, chan map[string]any) {
	t.Helper()
	bodies := make(chan map[string]any, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		ents, _ := os.ReadDir(dir)
		body["_grants"] = len(ents)
		bodies <- body
		if block != nil {
			<-block
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"run_id":"run_1","status":"started"}`))
	}))
	t.Cleanup(srv.Close)
	return &hermes.Client{BaseURL: srv.URL, Key: func() string { return "k" }}, bodies
}

func grantHandler(c *hermes.Client) *Handler {
	return &Handler{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Agent: c}
}

func TestStartAgentRunGrantLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grants")
	t.Setenv(BypassGrantDirEnv, dir)
	c, bodies := grantAgent(t, dir, nil)
	h := grantHandler(c)
	rr := hermes.RunRequest{Input: "x", SessionKey: "thr-1"}

	// Bypass run: grant present during the call, gone after.
	tk := &taskState{taskID: "t1", bypass: true}
	if _, err := h.startAgentRun(context.Background(), tk, rr, time.Time{}); err != nil {
		t.Fatal(err)
	}
	b := <-bodies
	if b["approval_mode"] != "off" || b["subagent_auto_approve"] != true || len(b["bypass_grant"].(string)) != 64 || b["_grants"] != 1 {
		t.Fatalf("bypass start body %v", b)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("grant left: %v", ents)
	}

	// Ordinary run: no bypass fields, even if a stale rr carried them.
	stale := rr
	stale.ApprovalMode, stale.SubagentAutoApprove, stale.BypassGrant = "off", true, "forged"
	if _, err := h.startAgentRun(context.Background(), &taskState{taskID: "t2"}, stale, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b := <-bodies; b["approval_mode"] != nil || b["bypass_grant"] != nil || b["subagent_auto_approve"] != nil {
		t.Fatalf("plain start body %v", b)
	}

	// Queued for 30 minutes or more: starts without Bypass.
	if _, err := h.startAgentRun(context.Background(), &taskState{taskID: "t3", bypass: true}, rr, time.Now().Add(-31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if b := <-bodies; b["approval_mode"] != nil || b["bypass_grant"] != nil {
		t.Fatalf("stale queued start body %v", b)
	}
	// Queued briefly: still Bypass.
	if _, err := h.startAgentRun(context.Background(), &taskState{taskID: "t4", bypass: true}, rr, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if b := <-bodies; b["approval_mode"] != "off" {
		t.Fatalf("queued start body %v", b)
	}

	// Stopped before it started: no grant.
	st := &taskState{taskID: "t5", bypass: true, stopping: true}
	if _, err := h.startAgentRun(context.Background(), st, rr, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b := <-bodies; b["approval_mode"] != nil {
		t.Fatalf("stopped start body %v", b)
	}

	// No session key the agent could check: no grant, no bypass.
	if _, err := h.startAgentRun(context.Background(), &taskState{taskID: "t6", bypass: true}, hermes.RunRequest{Input: "x"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b := <-bodies; b["approval_mode"] != nil {
		t.Fatalf("no-session start body %v", b)
	}
}

func TestStartAgentRunWithoutGrantDirSendsNoBypass(t *testing.T) {
	// The parent of the grant dir (the link's RuntimeDirectory) is missing: never created here.
	dir := filepath.Join(t.TempDir(), "missing-runtime", "grants")
	t.Setenv(BypassGrantDirEnv, dir)
	c, bodies := grantAgent(t, dir, nil)
	h := grantHandler(c)
	if _, err := h.startAgentRun(context.Background(), &taskState{taskID: "t1", bypass: true}, hermes.RunRequest{Input: "x", SessionKey: "thr"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b := <-bodies; b["approval_mode"] != nil || b["bypass_grant"] != nil || b["subagent_auto_approve"] != nil {
		t.Fatalf("body %v", b)
	}
	if _, err := os.Stat(filepath.Dir(dir)); err == nil {
		t.Fatal("grant dir parent was created")
	}
}

func TestStopDropsInFlightGrant(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grants")
	t.Setenv(BypassGrantDirEnv, dir)
	block := make(chan struct{})
	c, bodies := grantAgent(t, dir, block)
	h := grantHandler(c)
	tk := &taskState{taskID: "t1", bypass: true}
	done := make(chan error, 1)
	go func() {
		_, err := h.startAgentRun(context.Background(), tk, hermes.RunRequest{Input: "x", SessionKey: "thr"}, time.Time{})
		done <- err
	}()
	if b := <-bodies; b["_grants"] != 1 {
		t.Fatalf("no grant while starting: %v", b)
	}
	tk.dropBypassGrant() // what handleStop does
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("grant still there after stop: %v", ents)
	}
	close(block)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSweepBypassGrants(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "grants")
	t.Setenv(BypassGrantDirEnv, dir)
	if _, _, err := createBypassGrant("thr"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := createBypassGrant("thr2"); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 2 {
		t.Fatalf("want 2 grants, have %v", ents)
	}
	SweepBypassGrants()
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("sweep left %v", ents)
	}
}
