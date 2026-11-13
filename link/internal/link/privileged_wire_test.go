package link

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synus/link/internal/delegate"
)

type privOutcome struct {
	rep delegate.PrivReply
	err error
}

func privSetup(t *testing.T) (*env, *replayAgent, string) {
	t.Helper()
	e, ra := newReplayEnv(t)
	spool := newPrivSpool(t)
	e.h.SetPrivBroker(NewPrivBroker(spool))
	return e, ra, spool
}

func TestPrivilegedCardApproveOnceRunsAndReturnsOutput(t *testing.T) {
	e, ra, spool := privSetup(t)
	c := e.start(t)
	hello := e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	if !strings.Contains(string(hello[len(hello)-1].Data), CapPrivileged) {
		t.Fatalf("CapPrivileged not announced: %s", hello[len(hello)-1].Data)
	}
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("install nginx")))
	s := ra.waitStart(t, 1)

	out := make(chan privOutcome, 1)
	go func() {
		r, err := e.h.Privileged(context.Background(), "t1", "apt.install", []string{"nginx"}, nil)
		out <- privOutcome{r, err}
	}()
	seen := e.hub.waitFor(t, "privileged card", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), `"kind":"privileged"`)
	})
	ap := events(t, seen)
	card := ap[len(ap)-1].Payload
	id, _ := card["approval_id"].(string)
	if id == "" || card["kind"] != "privileged" {
		t.Fatalf("card: %v", card)
	}
	if ch, _ := card["choices"].([]any); len(ch) != 2 || ch[0] != "once" || ch[1] != "deny" {
		t.Fatalf("choices: %v", card["choices"])
	}
	pv, _ := card["privileged"].(map[string]any)
	if pv["verb"] != "apt.install" {
		t.Fatalf("privileged: %v", pv)
	}
	if len(listDir(t, filepath.Join(spool, "requests"))) != 0 {
		t.Fatal("request queued before approval")
	}

	// session / always are refused and leave the card pending.
	for _, ch := range []string{"session", "always"} {
		fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "approve", Choice: ch})
		if a := lastAck(t, e.hub.waitFor(t, "ack "+ch, ackFor(fr.ID))); a.OK {
			t.Fatalf("%s accepted for a root action", ch)
		}
	}
	if len(listDir(t, filepath.Join(spool, "requests"))) != 0 {
		t.Fatal("request queued by a refused choice")
	}
	select {
	case <-out:
		t.Fatal("call returned before an answer")
	default:
	}

	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "approve", Choice: "once"})
	if a := lastAck(t, e.hub.waitFor(t, "ack once", ackFor(fr.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}
	reqs := listDir(t, filepath.Join(spool, "requests"))
	if len(reqs) != 1 || len(listDir(t, filepath.Join(spool, "approvals"))) != 1 {
		t.Fatalf("spool: requests=%v", reqs)
	}
	// The fake broker answers.
	rid := strings.TrimSuffix(reqs[0], ".req")
	_ = os.WriteFile(filepath.Join(spool, "responses", rid+".out"), []byte("installed nginx\n"), 0o600)
	_ = os.WriteFile(filepath.Join(spool, "responses", rid+".result"), []byte("synus-broker-result v1\nstatus=ok\nexit=0\n"), 0o600)
	select {
	case o := <-out:
		if o.err != nil || o.rep.Status != "ok" || o.rep.Output != "installed nginx\n" {
			t.Fatalf("outcome: %+v", o)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call did not return")
	}
	// Single use: a second answer to the same card is not accepted as a privileged approval.
	fr = e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "approve", Choice: "once"})
	if a := lastAck(t, e.hub.waitFor(t, "ack replay", ackFor(fr.ID))); a.OK {
		t.Fatal("approval replayed")
	}
	if n := len(listDir(t, filepath.Join(spool, "requests"))); n != 1 {
		t.Fatalf("replay queued another request: %d", n)
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}

func TestPrivilegedDenyWritesNothing(t *testing.T) {
	e, ra, spool := privSetup(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("x")))
	s := ra.waitStart(t, 1)
	out := make(chan privOutcome, 1)
	go func() {
		r, err := e.h.Privileged(context.Background(), "t1", "ufw.allow", []string{"8080", "tcp"}, nil)
		out <- privOutcome{r, err}
	}()
	seen := e.hub.waitFor(t, "card", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), `"kind":"privileged"`)
	})
	ev := events(t, seen)
	id, _ := ev[len(ev)-1].Payload["approval_id"].(string)
	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "deny"})
	if a := lastAck(t, e.hub.waitFor(t, "ack", ackFor(fr.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}
	select {
	case o := <-out:
		if o.err != nil || o.rep.Status != "denied" {
			t.Fatalf("outcome: %+v", o)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no return")
	}
	for _, d := range []string{"requests", "approvals"} {
		if n := listDir(t, filepath.Join(spool, d)); len(n) != 0 {
			t.Fatalf("%s not empty: %v", d, n)
		}
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}

func TestPrivilegedRejectsBadRequestsWithoutACard(t *testing.T) {
	e, ra, _ := privSetup(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("x")))
	s := ra.waitStart(t, 1)
	if _, err := e.h.Privileged(context.Background(), "t1", "bash", []string{"-c", "id"}, nil); err == nil {
		t.Fatal("non-allowlisted verb accepted")
	}
	if _, err := e.h.Privileged(context.Background(), "t1", "apt.remove", []string{"sudo"}, nil); err == nil {
		t.Fatal("protected package accepted")
	}
	if _, err := e.h.Privileged(context.Background(), "nope", "apt.update", nil, nil); err == nil {
		t.Fatal("unknown task accepted")
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}

func TestPrivilegedNoBrokerNoCap(t *testing.T) {
	if _, err := os.Stat(filepath.Join(DefaultPrivSpool, "requests")); err == nil {
		t.Skip("a real broker spool exists")
	}
	e, _ := newReplayEnv(t)
	for _, c := range e.h.Caps() {
		if c == CapPrivileged {
			t.Fatal("CapPrivileged announced without a broker")
		}
	}
	if _, err := e.h.Privileged(context.Background(), "t1", "apt.update", nil, nil); err == nil {
		t.Fatal("expected an error")
	}
}
