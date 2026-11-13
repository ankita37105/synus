package link

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synus/link/internal/delegate"
	"github.com/synus/link/internal/secretscli"
	"github.com/synus/link/internal/vaultd"
)

// secretRig runs a real vaultd behind two sockets (agent uid, link uid) and points the handler's vault client
// at the link one. The agent socket is where the synus-secrets CLI would call exec_env.
func secretRig(t *testing.T, h *Handler) (agent *vaultd.Client) {
	t.Helper()
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	st, err := vaultd.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := vaultd.NewWithStore(vaultd.Config{AgentUID: 1000, LinkUID: 1001}, st)
	sd, _ := os.MkdirTemp("", "sa")
	t.Cleanup(func() { _ = os.RemoveAll(sd) })
	start := func(name string, uid int) string {
		s := &vaultd.Server{D: d, Path: filepath.Join(sd, name), PeerFn: func(net.Conn) (vaultd.Peer, error) { return vaultd.Peer{UID: uid, PID: 7}, nil }}
		if err := s.Listen(); err != nil {
			t.Skip("unix sockets unavailable:", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() { _ = s.Serve(ctx) }()
		t.Cleanup(func() { cancel(); _ = s.Close() })
		return s.Path
	}
	agentSock, linkSock := start("a.sock", 1000), start("l.sock", 1001)
	t.Setenv("SYNUS_VAULT_SOCK", linkSock)
	h.SetVaultClient(&vaultd.Client{Path: linkSock})
	agent = &vaultd.Client{Path: agentSock}
	if err := agent.Do(context.Background(), "put_env", map[string]any{"id": "e1", "label": "Shop", "site_url": "https://shop.example",
		"username": "bob", "password": "pw-SECRET-RUN"}, nil); err != nil {
		t.Fatal(err)
	}
	return agent
}

type secretOutcome struct {
	rep delegate.SecretReply
	err error
}

func askSecret(h *Handler, labels []string, argv []string) chan secretOutcome {
	out := make(chan secretOutcome, 1)
	go func() {
		r, err := h.ApproveSecretRun(context.Background(), "t1", labels, vaultd.ArgvSHA256(argv), argv)
		out <- secretOutcome{r, err}
	}()
	return out
}

// waitSecretCard waits for the next approval card on the hub and returns its id and payload.
func waitSecretCard(t *testing.T, e *env) (id string, card map[string]any) {
	t.Helper()
	seen := e.hub.waitFor(t, "secret card", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), `"approval_request"`)
	})
	ev := events(t, seen)
	card = ev[len(ev)-1].Payload
	id, _ = card["approval_id"].(string)
	return id, card
}

func TestSecretRunCardShowsExactCommandAndIssuesTokenOnApprove(t *testing.T) {
	e, ra := newReplayEnv(t)
	agent := secretRig(t, e.h)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("call the shop api")))
	s := ra.waitStart(t, 1)

	argv := []string{"curl", "-H", "X-Key: $KEY", "https://api.shop.example/orders?a=b c"}
	out := askSecret(e.h, []string{"Shop"}, argv)
	id, card := waitSecretCard(t, e)
	if id == "" || card["kind"] != "command" {
		t.Fatalf("card: %v", card)
	}
	cmd, _ := card["command"].(string)
	if cmd != `curl -H 'X-Key: $KEY' 'https://api.shop.example/orders?a=b c'` {
		t.Fatalf("card does not show the exact command: %q", cmd)
	}
	if sum, _ := card["summary"].(string); !strings.Contains(sum, "Shop") {
		t.Fatalf("label missing from the card: %q", sum)
	}
	if ch, _ := card["choices"].([]any); len(ch) != 4 || ch[0] != "once" || ch[3] != "deny" {
		t.Fatalf("choices: %v", card["choices"])
	}
	select {
	case <-out:
		t.Fatal("returned before an answer")
	default:
	}
	// A respond for another task is refused and leaves the card pending.
	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "other", ApprovalID: id, Decision: "approve"})
	if a := lastAck(t, e.hub.waitFor(t, "ack other", ackFor(fr.ID))); a.OK {
		t.Fatal("another task answered the card")
	}
	fr = e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "approve", Choice: "once"})
	if a := lastAck(t, e.hub.waitFor(t, "ack once", ackFor(fr.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}
	var o secretOutcome
	select {
	case o = <-out:
	case <-time.After(5 * time.Second):
		t.Fatal("no return")
	}
	if o.err != nil || o.rep.Status != "ok" || o.rep.Token == "" {
		t.Fatalf("%+v", o)
	}
	// The token works for exactly this command and labels, once.
	args := map[string]any{"labels": []string{"Shop"}, "argv_sha256": vaultd.ArgvSHA256(argv), "approval_token": o.rep.Token}
	var res struct {
		Env map[string]string `json:"env"`
	}
	if err := agent.Do(context.Background(), "exec_env", args, &res); err != nil || res.Env["SYNUS_SECRET_SHOP_PASSWORD"] != "pw-SECRET-RUN" {
		t.Fatalf("%v %v", err, res)
	}
	if err := agent.Do(context.Background(), "exec_env", args, &res); err == nil {
		t.Fatal("token reused")
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}

func TestSecretRunTokenIsBoundToTheApprovedCommand(t *testing.T) {
	e, ra := newReplayEnv(t)
	agent := secretRig(t, e.h)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("x")))
	s := ra.waitStart(t, 1)
	argv := []string{"echo", "hi"}
	out := askSecret(e.h, []string{"Shop"}, argv)
	id, _ := waitSecretCard(t, e)
	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "approve"})
	e.hub.waitFor(t, "ack", ackFor(fr.ID))
	o := <-out
	if o.rep.Token == "" {
		t.Fatalf("%+v", o)
	}
	var res map[string]any
	// A different command with the same token: refused (and the token is burnt).
	bad := map[string]any{"labels": []string{"Shop"}, "argv_sha256": vaultd.ArgvSHA256([]string{"cat", "/etc/passwd"}), "approval_token": o.rep.Token}
	if err := agent.Do(context.Background(), "exec_env", bad, &res); err == nil {
		t.Fatal("token accepted for another command")
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}

func TestSecretRunDenyGivesNoTokenAndClearAnswer(t *testing.T) {
	e, ra := newReplayEnv(t)
	secretRig(t, e.h)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("x")))
	s := ra.waitStart(t, 1)
	out := askSecret(e.h, []string{"Shop"}, []string{"echo", "hi"})
	id, _ := waitSecretCard(t, e)
	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "deny"})
	if a := lastAck(t, e.hub.waitFor(t, "ack", ackFor(fr.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}
	o := <-out
	if o.err != nil || o.rep.Status != "denied" || o.rep.Token != "" || o.rep.Code != "denied" {
		t.Fatalf("%+v", o)
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}

func TestSecretRunAlwaysAndSessionAreRememberedPerLabelAndCommand(t *testing.T) {
	e, ra := newReplayEnv(t)
	secretRig(t, e.h)
	e.h.RulesFile = filepath.Join(t.TempDir(), "rules.json")
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("x")))
	s := ra.waitStart(t, 1)

	// always: first call needs a card, the identical second call does not.
	argv := []string{"make", "deploy"}
	out := askSecret(e.h, []string{"Shop"}, argv)
	id, _ := waitSecretCard(t, e)
	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "approve", Choice: "always"})
	e.hub.waitFor(t, "ack always", ackFor(fr.ID))
	if o := <-out; o.rep.Token == "" {
		t.Fatalf("%+v", o)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.h.RulesFile), "secret_approvals.json")); err != nil {
		t.Fatalf("always not persisted: %v", err)
	}
	// Remembered: it returns on its own (a card would block until the user answers).
	select {
	case o := <-askSecret(e.h, []string{"shop"}, argv): // label case does not matter
		if o.err != nil || o.rep.Token == "" {
			t.Fatalf("remembered approval not used: %+v", o)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("an always-allowed command waited for a card")
	}
	// A different command (or label set) still asks.
	other := askSecret(e.h, []string{"Shop"}, []string{"make", "destroy"})
	id2, card2 := waitSecretCard(t, e)
	if card2["command"] != "make destroy" {
		t.Fatalf("%v", card2)
	}
	fr = e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id2, Decision: "approve", Choice: "session"})
	e.hub.waitFor(t, "ack session", ackFor(fr.ID))
	if o := <-other; o.rep.Token == "" {
		t.Fatalf("%+v", o)
	}
	// session is remembered in memory but not on disk.
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(e.h.RulesFile), "secret_approvals.json"))
	var saved struct {
		Keys []string `json:"keys"`
	}
	if err := json.Unmarshal(b, &saved); err != nil || len(saved.Keys) != 1 {
		t.Fatalf("only the always choice may be persisted: %s", b)
	}
	select {
	case o := <-askSecret(e.h, []string{"Shop"}, []string{"make", "destroy"}):
		if o.rep.Token == "" {
			t.Fatalf("%+v", o)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a session-allowed command waited for a card")
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}

func TestSecretRunRefusesMismatchedHashAndDisguisedText(t *testing.T) {
	e, _ := newReplayEnv(t)
	secretRig(t, e.h)
	ctx := context.Background()
	if _, err := e.h.ApproveSecretRun(ctx, "t1", []string{"Shop"}, strings.Repeat("0", 64), []string{"echo", "hi"}); err == nil {
		t.Fatal("hash mismatch accepted")
	}
	evil := []string{"echo", "safe‮; rm -rf ~"}
	if _, err := e.h.ApproveSecretRun(ctx, "t1", []string{"Shop"}, vaultd.ArgvSHA256(evil), evil); err == nil {
		t.Fatal("bidi override accepted on a card")
	}
	long := []string{"echo", strings.Repeat("a", SecretMaxCommandChars+10)}
	if _, err := e.h.ApproveSecretRun(ctx, "t1", []string{"Shop"}, vaultd.ArgvSHA256(long), long); err == nil {
		t.Fatal("a command that cannot be shown in full was accepted")
	}
	if _, err := e.h.ApproveSecretRun(ctx, "nope", []string{"Shop"}, vaultd.ArgvSHA256([]string{"x"}), []string{"x"}); err == nil {
		t.Fatal("unknown task accepted")
	}
}

// The CLI half and the link half over a real delegation socket: approve, then the CLI's retry of exec_env works.
func TestSecretsCLIGetsTokenFromLinkOverDelegationSocket(t *testing.T) {
	e, ra := newReplayEnv(t)
	agent := secretRig(t, e.h)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("x")))
	s := ra.waitStart(t, 1)

	dir, _ := os.MkdirTemp("", "ds")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "link.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("unix sockets unavailable:", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = (&delegate.Server{Broker: e.h}).Serve(ctx, ln) }()
	t.Setenv("SYNUS_LINK_SOCK", sock)
	t.Setenv("SYNUS_TASK_ID", "t1")
	t.Setenv("SYNUS_SECRETS_APPROVAL_TOKEN", "")

	argv := []string{"echo", "hi"}
	type res struct {
		tok string
		err error
	}
	got := make(chan res, 1)
	go func() {
		tok, err := secretscli.DefaultApprover(context.Background(), []string{"Shop"}, secretscli.ArgvSHA256(argv), argv)
		got <- res{tok, err}
	}()
	id, card := waitSecretCard(t, e)
	if card["command"] != "echo hi" {
		t.Fatalf("%v", card)
	}
	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: id, Decision: "approve"})
	e.hub.waitFor(t, "ack", ackFor(fr.ID))
	r := <-got
	if r.err != nil || r.tok == "" {
		t.Fatalf("%+v", r)
	}
	var out struct {
		Env map[string]string `json:"env"`
	}
	if err := agent.Do(context.Background(), "exec_env", map[string]any{"labels": []string{"Shop"},
		"argv_sha256": secretscli.ArgvSHA256(argv), "approval_token": r.tok}, &out); err != nil || out.Env["SYNUS_SECRET_SHOP_USERNAME"] != "bob" {
		t.Fatalf("%v %v", err, out)
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
	ra.closeRun(s.RunID)
}
