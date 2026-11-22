package orch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

// lastRun is the newest run frame sent to node.
func (e *env) lastRun(node contracts.Node) wire.RunData {
	e.t.Helper()
	frames := e.link.of(node.ID, wire.FrameRun)
	if len(frames) == 0 {
		e.t.Fatal("no run frame sent")
	}
	return runOf(e.t, frames[len(frames)-1])
}

func TestHubRun_ApprovalsFromThreadSettings(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	plain := e.chat(n, "", "hello")
	if _, err := e.o.Launch(e.ctx, plain); err != nil {
		t.Fatal(err)
	}
	if r := e.lastRun(n); r.Approvals != "" || r.Mission != nil || r.FollowUp != nil || r.Models != nil {
		t.Fatalf("plain run carries extras: %+v", r)
	}
	raw := e.link.of(n.ID, wire.FrameRun)[0]
	for _, k := range []string{`"approvals"`, `"models"`, `"mission"`, `"followup"`} {
		if strings.Contains(string(raw), k) {
			t.Fatalf("plain run frame has %s: %s", k, raw)
		}
	}

	bypassed := e.chat(n, "", "do it")
	if err := e.st.PutThreadSettings(e.ctx, contracts.ThreadSettings{ThreadID: bypassed.ThreadID, UserID: e.user, Bypass: true, UpdatedAt: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.o.Launch(e.ctx, bypassed); err != nil {
		t.Fatal(err)
	}
	if r := e.lastRun(n); r.Approvals != wire.ApprovalsBypass {
		t.Fatalf("approvals = %q, want bypass", r.Approvals)
	}
	// A helper follow-up in the same Bypass chat still asks for approvals: its
	// brief is the helper's agent-written goal and summary.
	th, _ := e.st.GetThread(e.ctx, e.user, bypassed.ThreadID)
	fu := e.chatIn(th, n, "", "keep going")
	if _, err := e.o.LaunchWith(e.ctx, fu, RunOptions{FollowUp: &wire.RunFollowUp{AgentID: "ag1", Name: "Tester", Goal: "g", Summary: "s"}}); err != nil {
		t.Fatal(err)
	}
	if r := e.lastRun(n); r.Approvals != "" || r.FollowUp == nil {
		t.Fatalf("follow-up approvals = %q", r.Approvals)
	}
}

func TestHubRun_LaunchWithFollowUpAndRoster(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	task := e.chat(n, "", "and now add tests")
	fu := &wire.RunFollowUp{AgentID: "ag1", Name: "Tester", Goal: strings.Repeat("g", 9000), Summary: "wrote tests", Files: nil}
	roster := []wire.RunModel{{SecretID: "sec-a", Model: "m1", Tier: TierStrong, Label: "M1"}}
	if _, err := e.o.LaunchWith(e.ctx, task, RunOptions{FollowUp: fu, Models: roster}); err != nil {
		t.Fatal(err)
	}
	r := e.lastRun(n)
	if r.FollowUp == nil || r.FollowUp.AgentID != "ag1" || r.FollowUp.Name != "Tester" || r.FollowUp.Summary != "wrote tests" {
		t.Fatalf("followup = %+v", r.FollowUp)
	}
	if len([]rune(r.FollowUp.Goal)) != wire.MaxFollowUpGoalChars || r.FollowUp.Files == nil {
		t.Fatalf("followup goal not clipped / files nil: %d %v", len(r.FollowUp.Goal), r.FollowUp.Files)
	}
	if len(r.Models) != 1 || r.Models[0].Model != "m1" || r.Models[0].Tier != TierStrong {
		t.Fatalf("models = %+v", r.Models)
	}
	if last := r.Messages[len(r.Messages)-1]; last.Content != "and now add tests" {
		t.Fatalf("last message = %+v", last)
	}
	// Options are forgotten once the task finishes.
	e.finish(task.ID, contracts.TaskDone)
	e.o.Wait()
	if got := e.o.runOptions(task.ID); !got.empty() {
		t.Fatalf("run options kept after finish: %+v", got)
	}
}

func TestHubRun_MissionCycleFrame(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	th, err := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	e.chatIn(th, n, "", "build me a site") // earlier history
	if err := e.st.PutMission(e.ctx, contracts.Mission{ThreadID: th.ID, UserID: e.user, NodeID: n.ID, Goal: "build me a site",
		State: contracts.MissionActive, Cycle: 2, DailyCap: 200, LastReport: "made the header", Needs: []string{}}); err != nil {
		t.Fatal(err)
	}
	task, err := e.st.CreateTask(e.ctx, contracts.Task{ID: "cyc2", UserID: e.user, ThreadID: th.ID, NodeID: n.ID, Title: MissionTitlePrefix + "2",
		Status: contracts.TaskQueued, Mode: "deep", Model: "model-a", ModelSecretID: "sec-a", Prompt: "Keep working: next batch"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.o.Launch(e.ctx, task); err != nil {
		t.Fatal(err)
	}
	var r wire.RunData
	for _, raw := range e.link.of(n.ID, wire.FrameRun) {
		if x := runOf(t, raw); x.TaskID == "cyc2" {
			r = x
		}
	}
	if r.Mission == nil || r.Mission.Goal != "build me a site" || r.Mission.Cycle != 2 || r.Mission.LastReport != "made the header" || r.Mission.Tracker != MissionTracker {
		t.Fatalf("mission = %+v", r.Mission)
	}
	last := r.Messages[len(r.Messages)-1]
	if last.Role != "user" || last.Content != "Keep working: next batch" {
		t.Fatalf("last message = %+v", last)
	}
}

// hubAutoEnv: a server that only reaches hub-stored keys through the proxy.
func hubAutoEnv(t *testing.T) (*env, contracts.Node) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{noKey: true})
	n = e.setCaps(n, wire.CapHubLLM)
	for _, s := range []struct{ id, def string }{{"hk1", "claude-opus-5-5"}, {"hk2", "gpt-5.5-mini"}} {
		meta := json.RawMessage(`{"storage":"hub","provider":"x","default_model":"` + s.def + `"}`)
		if _, err := e.st.CreateSecret(e.ctx, contracts.Secret{ID: s.id, UserID: e.user, Kind: "model", Label: s.id, Meta: meta}, nil); err != nil {
			t.Fatal(err)
		}
	}
	return e, n
}

func TestHubRun_AutoOnServerPicksAndBuildsRoster(t *testing.T) {
	e, n := hubAutoEnv(t)
	e.o.SetAutoSource(func(context.Context, string) ([]llm.Candidate, error) {
		return []llm.Candidate{
			llm.NewCandidate("hk1", "x", "claude-haiku-4-5"),
			llm.NewCandidate("hk1", "x", "claude-opus-5-5"),
			llm.NewCandidate("hk2", "x", "gpt-5.5-nano"),
			llm.NewCandidate("hk2", "x", "text-embedding-3"),
			llm.NewCandidate("gone", "x", "ghost-model"), // unknown key: skipped
		}, nil
	})
	r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "auto", Mode: "deep", Text: "build a dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Auto || r.Secret.ID != "hk1" || r.Model != "claude-opus-5-5" {
		t.Fatalf("auto pick = %v %s %s", r.Auto, r.Secret.ID, r.Model)
	}
	want := []wire.RunModel{
		{SecretID: "hk1", Model: "claude-opus-5-5", Tier: TierStrong, Label: "Claude Opus 5.5"},
		{SecretID: "hk1", Model: "claude-haiku-4-5", Tier: TierFast, Label: "Claude Haiku 4.5"},
		{SecretID: "hk2", Model: "gpt-5.5-nano", Tier: TierCheap, Label: "GPT 5.5 Nano"},
	}
	if len(r.Roster) != len(want) {
		t.Fatalf("roster = %+v", r.Roster)
	}
	for i := range want {
		if r.Roster[i] != want[i] {
			t.Fatalf("roster[%d] = %+v, want %+v", i, r.Roster[i], want[i])
		}
	}
	// With no model proven on tools yet, a short chat still runs on the
	// strongest key's default model (an unproven fast model may fake tool output).
	r, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "auto", Mode: "fast", Text: "hi"})
	if err != nil || r.Model != "claude-opus-5-5" {
		t.Fatalf("short chat = %s %v", r.Model, err)
	}
	// Scoped per-task tokens only allow the run's own key: the roster stays on it.
	e.o.SetScopeMinter(func(ScopeIn) string { return "tok" })
	r, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "auto", Mode: "deep"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range r.Roster {
		if m.SecretID != r.Secret.ID {
			t.Fatalf("scoped roster left the run's key: %+v", r.Roster)
		}
	}
	// A named model is not Auto.
	r, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "claude-opus-5-5"})
	if err != nil || r.Auto || r.Roster != nil {
		t.Fatalf("named model = %+v %v", r, err)
	}
}

func TestHubRun_AutoWithoutSourceUsesDefaultModels(t *testing.T) {
	e, n := hubAutoEnv(t)
	r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", Model: "auto", Mode: "deep"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Node.ID != n.ID || !r.Auto || r.Model != "claude-opus-5-5" || len(r.Roster) != 2 || r.Roster[1].Tier != TierFast {
		t.Fatalf("auto = %+v", r)
	}
}

// A server with only a sealed key (no hub_llm) still gets Auto: the roster
// comes from the key sealed on it (round two, contract 4.3). Also via node "auto".
func TestHubRun_AutoNeedsProxy(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{}) // sealed key, no hub_llm
	for _, id := range []string{n.ID, "auto"} {
		r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: id, Model: "auto"})
		if err != nil || !r.Auto || r.Model != "model-a" || len(r.Roster) != 1 || r.Roster[0].Model != "model-a" {
			t.Fatalf("auto on sealed-only server (%s) = %+v %v", id, r, err)
		}
	}
}

func TestHubRun_ModelLabel(t *testing.T) {
	for in, want := range map[string]string{
		"anthropic/claude-opus-5-5":  "Claude Opus 5.5",
		"gpt-5.5-mini":               "GPT 5.5 Mini",
		"gemini-2.5-flash":           "Gemini 2.5 Flash",
		"claude-3-5-sonnet-20241022": "Claude 3.5 Sonnet 20241022",
		"deepseek/deepseek-r1:free":  "Deepseek R1",
		"":                           "",
	} {
		if got := ModelLabel(in); got != want {
			t.Errorf("ModelLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
