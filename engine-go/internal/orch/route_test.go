package orch

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

func (e *env) setCaps(n contracts.Node, caps ...string) contracts.Node {
	e.t.Helper()
	n, err := e.st.UpdateNode(e.ctx, n.UserID, n.ID, contracts.NodePatch{Caps: &caps})
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// "auto" plus a thread with an earlier server run picks the same server, even
// when another one is lighter; a brand-new thread still picks the best one.
func TestRoute_AutoRespectsThreadServer(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{cpu: 90})
	b := e.node("b", nodeOpt{cpu: 1})
	th, err := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", ThreadID: th.ID}); err != nil || r.Node.ID != b.ID {
		t.Fatalf("first run = %v %v, want the lightest (b)", r.Node.Name, err)
	}
	e.chatIn(th, a, "", "earlier run on a") // the thread's first run pinned it to a
	for _, nodeID := range []string{"", "auto"} {
		r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: nodeID, ThreadID: th.ID})
		if err != nil || r.Node.ID != a.ID {
			t.Fatalf("node_id %q on a pinned thread = %v %v, want a", nodeID, r.Node.Name, err)
		}
	}
	// A cloud run does not pin; an explicit server overrides.
	th2, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t2"})
	if _, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th2.ID, NodeID: "cloud", Status: contracts.TaskDone}); err != nil {
		t.Fatal(err)
	}
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", ThreadID: th2.ID, ThreadNodeID: "cloud"}); err != nil || r.Node.ID != b.ID {
		t.Fatalf("cloud thread = %v %v", r.Node.Name, err)
	}
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: b.ID, ThreadID: th.ID}); err != nil || r.Node.ID != b.ID {
		t.Fatalf("explicit over pin = %v %v", r.Node.Name, err)
	}
	// The pinned server going offline is NOT replaced by another one.
	e.link.setOnline(a.ID, false)
	_, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto", ThreadID: th.ID})
	if oe := asErr(t, err); oe.NoServer == nil || oe.NoServer.NodeID != a.ID || oe.NoServer.Reason != wire.ReasonOffline {
		t.Fatalf("offline pinned server: %+v", oe)
	}
}

// No cloud fallback is possible from orch: every not-ready server says why.
func TestRoute_NotReadyReasons(t *testing.T) {
	e := newEnv(t)
	bad := false
	cases := []struct {
		name   string
		mutate func(n contracts.Node)
		reason string
	}{
		{"offline", func(n contracts.Node) { e.link.setOnline(n.ID, false) }, wire.ReasonOffline},
		{"installing", func(n contracts.Node) {
			s := contracts.NodeStatusInstalling
			e.st.UpdateNode(e.ctx, e.user, n.ID, contracts.NodePatch{Status: &s})
		}, wire.ReasonInstalling},
		{"updating", func(n contracts.Node) {
			s := contracts.NodeStatusUpdating
			e.st.UpdateNode(e.ctx, e.user, n.ID, contracts.NodePatch{Status: &s})
		}, wire.ReasonUpdating},
		{"error", func(n contracts.Node) {
			s := contracts.NodeStatusError
			e.st.UpdateNode(e.ctx, e.user, n.ID, contracts.NodePatch{Status: &s})
		}, wire.ReasonError},
		{"agent_down", func(n contracts.Node) {
			e.st.UpdateNode(e.ctx, e.user, n.ID, contracts.NodePatch{AgentOK: &bad})
		}, wire.ReasonAgentDown},
	}
	for _, c := range cases {
		n := e.node(c.name, nodeOpt{})
		c.mutate(n)
		for _, nodeID := range []string{n.ID, "auto"} {
			_, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: nodeID})
			oe := asErr(t, err)
			if oe.Status != 409 || oe.NoServer == nil || oe.NoServer.Reason != c.reason || oe.NoServer.NodeID != n.ID || oe.NoServer.NodeName != c.name {
				t.Fatalf("%s via %q: %+v / %+v", c.name, nodeID, oe, oe.NoServer)
			}
			if nodeID == "auto" {
				if oe.Code != wire.CodeNoServerReady {
					t.Fatalf("%s auto code = %q", c.name, oe.Code)
				}
			}
		}
		e.st.DeleteNode(e.ctx, e.user, n.ID)
	}
}

// A node whose agent is down is skipped by auto while a healthy one exists.
func TestRoute_AutoSkipsAgentDown(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{cpu: 1})
	b := e.node("b", nodeOpt{cpu: 80})
	down := false
	e.st.UpdateNode(e.ctx, e.user, a.ID, contracts.NodePatch{AgentOK: &down})
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: "auto"}); err != nil || r.Node.ID != b.ID {
		t.Fatalf("picked %v %v, want b", r.Node.Name, err)
	}
}

// A node with only hub-stored keys runs through the hub LLM proxy when it has
// the hub_llm capability, and says no_model_key otherwise.
func TestRoute_HubProxySecret(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{noKey: true})
	node := func() contracts.Node { g, _ := e.st.GetNode(e.ctx, e.user, n.ID); return g }
	meta := json.RawMessage(`{"storage":"hub","provider":"openai","default_model":"gpt-hub"}`)
	if _, err := e.st.CreateSecret(e.ctx, contracts.Secret{ID: "hubkey", UserID: e.user, Kind: "model", Label: "hub", Meta: meta}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID})
	if oe := asErr(t, err); oe.NoServer == nil || oe.NoServer.Reason != wire.ReasonNoModelKey {
		t.Fatalf("without hub_llm: %+v", oe)
	}
	_, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, SecretID: "hubkey"})
	if oe := asErr(t, err); oe.Code != "model_not_on_node" {
		t.Fatalf("forced hub key without hub_llm: %+v", oe)
	}
	e.setCaps(node(), wire.CapHubLLM)
	for _, in := range []ResolveIn{{NodeID: n.ID}, {NodeID: "auto"}, {NodeID: n.ID, SecretID: "hubkey"}, {NodeID: n.ID, PreferSecretID: "hubkey"}} {
		in.UserID = e.user
		r, err := e.o.ResolveServer(e.ctx, in)
		if err != nil || r.Secret.ID != "hubkey" || r.Model != "gpt-hub" || r.Node.ID != n.ID {
			t.Fatalf("%+v = %+v %v", in, r, err)
		}
	}
	// A BYOK key locked to the server keeps working and is preferred.
	if _, err := e.st.CreateSecret(e.ctx, contracts.Secret{ID: "byok", UserID: e.user, Kind: "model", Label: "b", Meta: json.RawMessage(`{"default_model":"m"}`)}, map[string]string{n.ID: "sealed"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AckSecret(e.ctx, e.user, n.ID, "byok", true, ""); err != nil {
		t.Fatal(err)
	}
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID}); err != nil || r.Secret.ID != "byok" {
		t.Fatalf("byok preferred: %+v %v", r.Secret.ID, err)
	}
	// "auto" as a model name means the key's default on a server.
	if r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "auto"}); err != nil || r.Model != "m" {
		t.Fatalf("auto model: %+v %v", r.Model, err)
	}
}

// A message during a server run becomes a steer frame; the message is saved on
// the running task.
func TestRoute_SteerRunningTask(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t"})
	task := e.chatIn(th, n, "", "first")
	running := contracts.TaskRunning
	if _, err := e.st.UpdateTask(e.ctx, e.user, task.ID, contracts.TaskPatch{Status: &running}); err != nil {
		t.Fatal(err)
	}

	// No steer capability (old link): normal task path.
	if _, _, ok, err := e.o.Steer(e.ctx, e.user, th.ID, "auto", "more"); ok || err != nil {
		t.Fatalf("without cap: ok=%v err=%v", ok, err)
	}
	n = e.setCaps(n, wire.CapSteer)
	// A different explicit server is a separate task.
	if _, _, ok, err := e.o.Steer(e.ctx, e.user, th.ID, "other", "more"); ok || err != nil {
		t.Fatalf("other server: ok=%v err=%v", ok, err)
	}

	type res struct {
		ok  bool
		err error
		msg contracts.Message
	}
	ch := make(chan res, 1)
	go func() {
		m, _, ok, err := e.o.Steer(e.ctx, e.user, th.ID, "", "also add tests")
		ch <- res{ok, err, m}
	}()
	eventually(t, "steer frame", func() bool { return len(e.link.of(n.ID, wire.FrameSteer)) == 1 })
	var sd wire.SteerData
	if err := json.Unmarshal(e.link.of(n.ID, wire.FrameSteer)[0], &sd); err != nil || sd.TaskID != task.ID || sd.Text != "also add tests" || sd.MessageID == "" {
		t.Fatalf("steer frame = %+v %v", sd, err)
	}
	e.link.mu.Lock()
	done := e.link.dones[len(e.link.dones)-1]
	e.link.mu.Unlock()
	done(linkhub.Ack{OK: true}, nil)
	r := <-ch
	if !r.ok || r.err != nil || r.msg.ID != sd.MessageID || r.msg.TaskID != task.ID {
		t.Fatalf("steer result = %+v", r)
	}
	ms, _ := e.st.ListMessages(e.ctx, e.user, th.ID)
	if last := ms[len(ms)-1]; last.Content != "also add tests" || last.TaskID != task.ID {
		t.Fatalf("saved message = %+v", last)
	}

	// The node says the task is not running: fall back to a normal task, nothing saved.
	go func() {
		_, _, ok, err := e.o.Steer(e.ctx, e.user, th.ID, "", "late")
		ch <- res{ok, err, contracts.Message{}}
	}()
	eventually(t, "second steer frame", func() bool { return len(e.link.of(n.ID, wire.FrameSteer)) == 2 })
	e.link.mu.Lock()
	done = e.link.dones[len(e.link.dones)-1]
	e.link.mu.Unlock()
	done(linkhub.Ack{OK: false, Error: "task not running", Raw: json.RawMessage(`{"ok":false,"code":"not_running"}`)}, nil)
	if r := <-ch; r.ok || r.err != nil {
		t.Fatalf("not_running = %+v", r)
	}
	if ms2, _ := e.st.ListMessages(e.ctx, e.user, th.ID); len(ms2) != len(ms) {
		t.Fatal("a refused steer must not save the message")
	}

	// A finished task is not steered.
	e.finish(task.ID, contracts.TaskDone)
	if _, _, ok, err := e.o.Steer(e.ctx, e.user, th.ID, "", "x"); ok || err != nil {
		t.Fatalf("finished: ok=%v err=%v", ok, err)
	}
}

// A quick chat whose run ack timed out and never reported is failed (it used to
// stay queued forever).
func TestRoute_UnackedQuickChatFails(t *testing.T) {
	e := newEnv(t)
	e.o.ackRecheckDelay = 20 * time.Millisecond
	n := e.node("a", nodeOpt{})
	task := e.chat(n, "", "hello")
	if _, err := e.o.Launch(e.ctx, task); err != nil {
		t.Fatal(err)
	}
	if cur := e.task(task.ID); cur.Status != contracts.TaskQueued {
		t.Fatalf("quick chat status = %s", cur.Status)
	}
	e.link.mu.Lock()
	done := e.link.dones[0]
	e.link.mu.Unlock()
	done(linkhub.Ack{}, linkhub.ErrTimeout)
	eventually(t, "unacked quick chat failed", func() bool { return e.task(task.ID).Status == contracts.TaskFailed })
	if len(e.link.of(n.ID, wire.FrameStop)) != 1 {
		t.Fatal("a stop frame should cancel a late start")
	}
}

// Attachments named in the message reach the run when the node has the files
// capability.
func TestRoute_RunAttachments(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	fs := files.NewFS(t.TempDir())
	e.o.SetFiles(fs)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t"})
	f, err := fs.Put(e.ctx, files.File{UserID: e.user, Name: "data.csv", Mime: "text/csv", ThreadID: th.ID}, []byte("a,b\n1,2\n"))
	if err != nil {
		t.Fatal(err)
	}
	content := "analyse this\n[Attached file: data.csv (file_id: " + f.ID + ")]\n[Attached file: ghost.txt (file_id: nope)]"
	task := e.chatIn(th, n, "", content)

	run, err := e.o.buildRun(e.ctx, task)
	if err != nil || len(run.Attachments) != 0 {
		t.Fatalf("without cap: %v %+v", err, run.Attachments)
	}
	e.setCaps(n, wire.CapFiles)
	run, err = e.o.buildRun(e.ctx, task)
	if err != nil || len(run.Attachments) != 1 {
		t.Fatalf("with cap: %v %+v", err, run.Attachments)
	}
	if a := run.Attachments[0]; a.FileID != f.ID || a.Name != "data.csv" || a.Mime != "text/csv" || a.Size != 8 {
		t.Fatalf("attachment = %+v", a)
	}
}
