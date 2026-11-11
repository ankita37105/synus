package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func twoUsers(t *testing.T, s *Store) (a, b contracts.User) {
	t.Helper()
	ctx := context.Background()
	a, err := s.CreateUser(ctx, "a@example.com", "A", "h")
	if err != nil {
		t.Fatal(err)
	}
	b, err = s.CreateUser(ctx, "b@example.com", "B", "h")
	if err != nil {
		t.Fatal(err)
	}
	return a, b
}

func TestNodes_CRUDIsolationAndTokens(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := twoUsers(t, s)

	n, err := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "vps1", Host: "1.2.3.4", Status: contracts.NodeStatusPendingHostConfirm, HostFingerprint: "SHA256:xyz"})
	if err != nil {
		t.Fatal(err)
	}
	if n.ID == "" || n.Port != 22 {
		t.Fatalf("node = %+v", n)
	}
	if _, err := s.GetNode(ctx, b.ID, n.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("user B read A's node: %v", err)
	}
	st := contracts.NodeStatusInstalling
	if _, err := s.UpdateNode(ctx, b.ID, n.ID, contracts.NodePatch{Status: &st}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("user B updated A's node: %v", err)
	}
	if err := s.DeleteNode(ctx, b.ID, n.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("user B deleted A's node: %v", err)
	}
	if l, _ := s.ListNodes(ctx, b.ID); len(l) != 0 {
		t.Fatalf("B sees %d nodes", len(l))
	}

	// Join token: single use, expiry, replace-on-reissue.
	if err := s.CreateJoinToken(ctx, b.ID, n.ID, "h1", time.Now().Add(time.Minute)); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B minted a token for A's node: %v", err)
	}
	if err := s.CreateJoinToken(ctx, a.ID, n.ID, "h1", time.Now().Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.JoinTokenValid(ctx, "h1", time.Now()); !ok {
		t.Fatal("fresh token should be valid")
	}
	reg := contracts.NodeRegistration{NodeTokenHash: "nt1", PubKey: "PK", AgentVersion: "1.0", Hostname: "myhost"}
	got, err := s.RedeemJoinToken(ctx, "h1", time.Now(), reg)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != n.ID || got.PubKey != "PK" || got.Host != "1.2.3.4" {
		t.Fatalf("redeemed = %+v (existing host must be kept)", got)
	}
	if _, err := s.RedeemJoinToken(ctx, "h1", time.Now(), reg); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Fatalf("token reuse: %v", err)
	}
	if ok, _ := s.JoinTokenValid(ctx, "h1", time.Now()); ok {
		t.Fatal("used token reported valid")
	}
	byTok, err := s.NodeByTokenHash(ctx, "nt1")
	if err != nil || byTok.ID != n.ID {
		t.Fatalf("NodeByTokenHash = %+v, %v", byTok, err)
	}
	if _, err := s.NodeByTokenHash(ctx, ""); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatal("empty token hash must never match (unregistered nodes have an empty hash)")
	}
	if has, _ := s.HasRegisteredNode(ctx, a.ID); !has {
		t.Fatal("A has a registered node")
	}
	if has, _ := s.HasRegisteredNode(ctx, b.ID); has {
		t.Fatal("B has none")
	}

	// Expired token.
	n2, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "vps2", Status: contracts.NodeStatusInstalling})
	_ = s.CreateJoinToken(ctx, a.ID, n2.ID, "h2", time.Now().Add(-time.Second))
	if _, err := s.RedeemJoinToken(ctx, "h2", time.Now(), reg); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Fatalf("expired token: %v", err)
	}
	// Reissuing invalidates the older unused token.
	_ = s.CreateJoinToken(ctx, a.ID, n2.ID, "h3", time.Now().Add(time.Minute))
	_ = s.CreateJoinToken(ctx, a.ID, n2.ID, "h4", time.Now().Add(time.Minute))
	if _, err := s.RedeemJoinToken(ctx, "h3", time.Now(), reg); !errors.Is(err, contracts.ErrTokenInvalid) {
		t.Fatalf("superseded token still works: %v", err)
	}
	// Unknown host gets the reported hostname.
	r2 := reg
	r2.NodeTokenHash = "nt2"
	got2, err := s.RedeemJoinToken(ctx, "h4", time.Now(), r2)
	if err != nil || got2.Host != "myhost" {
		t.Fatalf("host = %q err=%v", got2.Host, err)
	}

	// Patch + resources + offline reset.
	on := contracts.NodeStatusOnline
	now := time.Now().UTC().Truncate(time.Second)
	res := contracts.NodeResources{CPUPct: 12.5, MemUsedMB: 100, MemTotalMB: 2000, DiskUsedGB: 3.5, DiskTotalGB: 40}
	u, err := s.UpdateNode(ctx, a.ID, n.ID, contracts.NodePatch{Status: &on, Resources: &res, LastSeen: &now})
	if err != nil || u.Status != on || u.Resources != res || !u.LastSeen.Equal(now) {
		t.Fatalf("update = %+v, %v", u, err)
	}
	if err := s.MarkAllNodesOffline(ctx); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetNode(ctx, a.ID, n.ID); g.Status != contracts.NodeStatusOffline {
		t.Fatalf("status after reset = %s", g.Status)
	}
	if err := s.DeleteNode(ctx, a.ID, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NodeByTokenHash(ctx, "nt1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatal("node token must die with the node")
	}
}

func TestSecrets_CiphertextLifecycleAndIsolation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := twoUsers(t, s)
	n1, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n1", Status: contracts.NodeStatusOnline, PubKey: "pk"})
	n2, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n2", Status: contracts.NodeStatusOnline, PubKey: "pk"})
	nB, _ := s.CreateNode(ctx, contracts.Node{UserID: b.ID, Name: "nb", Status: contracts.NodeStatusOnline, PubKey: "pk"})

	meta := json.RawMessage(`{"provider":"openai"}`)
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, Kind: "model", Label: "x", Meta: meta}, map[string]string{nB.ID: "CIPHER"}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("sealing to another user's node: %v", err)
	}
	if l, _ := s.ListSecrets(ctx, a.ID); len(l) != 0 {
		t.Fatalf("failed create left %d secrets", len(l))
	}
	sec, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, Kind: "model", Label: "my key", Meta: meta},
		map[string]string{n1.ID: "CIPHER-1", n2.ID: "CIPHER-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sec.PendingNodes) != 2 || len(sec.Nodes) != 0 {
		t.Fatalf("secret = %+v", sec)
	}
	if has, _ := s.HasAckedModel(ctx, a.ID); has {
		t.Fatal("nothing acked yet")
	}
	if _, err := s.GetSecret(ctx, b.ID, sec.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B read A's secret: %v", err)
	}
	if _, err := s.DeleteSecret(ctx, b.ID, sec.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B deleted A's secret: %v", err)
	}
	lbl := "hack"
	if _, err := s.UpdateSecret(ctx, b.ID, sec.ID, &lbl, nil, nil); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B updated A's secret: %v", err)
	}

	pend, _ := s.PendingSecrets(ctx, n1.ID)
	if len(pend) != 1 || pend[0].Sealed != "CIPHER-1" {
		t.Fatalf("pending = %+v", pend)
	}
	// B cannot ack A's secret.
	if err := s.AckSecret(ctx, b.ID, n1.ID, sec.ID, true, ""); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user ack: %v", err)
	}
	if err := s.AckSecret(ctx, a.ID, n1.ID, sec.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PendingSecrets(ctx, n1.ID); len(p) != 0 {
		t.Fatal("acked secret still pending")
	}
	// The ciphertext column is physically empty after the ack.
	var sealed string
	if err := s.control.QueryRow(`SELECT sealed FROM secret_nodes WHERE secret_id=? AND node_id=?`, sec.ID, n1.ID).Scan(&sealed); err != nil || sealed != "" {
		t.Fatalf("ciphertext after ack = %q (%v)", sealed, err)
	}
	if p, _ := s.PendingSecrets(ctx, n2.ID); len(p) != 1 {
		t.Fatal("other node's blob must be untouched")
	}
	if has, _ := s.HasAckedModel(ctx, a.ID); !has {
		t.Fatal("has_model should be true after one ack")
	}
	if has, _ := s.HasAckedModel(ctx, b.ID); has {
		t.Fatal("B has no model")
	}
	if on, _ := s.ModelSecretOnNode(ctx, a.ID, sec.ID, n1.ID); !on {
		t.Fatal("secret should be on n1")
	}
	if on, _ := s.ModelSecretOnNode(ctx, a.ID, sec.ID, n2.ID); on {
		t.Fatal("secret is not acked on n2")
	}
	first, err := s.FirstModelSecretOnNode(ctx, a.ID, n1.ID)
	if err != nil || first.ID != sec.ID {
		t.Fatalf("first model = %+v, %v", first, err)
	}
	if _, err := s.FirstModelSecretOnNode(ctx, a.ID, n2.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatal("n2 has no model yet")
	}

	// A failed ack clears the blob and is not retried.
	if err := s.AckSecret(ctx, a.ID, n2.ID, sec.ID, false, "bad key"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PendingSecrets(ctx, n2.ID); len(p) != 0 {
		t.Fatal("failed secret retried forever")
	}
	if err := s.control.QueryRow(`SELECT sealed FROM secret_nodes WHERE secret_id=? AND node_id=?`, sec.ID, n2.ID).Scan(&sealed); err != nil || sealed != "" {
		t.Fatalf("ciphertext after failed ack = %q", sealed)
	}

	// Re-seal for n1 makes it pending again; label/meta update works.
	lbl = "renamed"
	upd, err := s.UpdateSecret(ctx, a.ID, sec.ID, &lbl, json.RawMessage(`{"provider":"anthropic"}`), map[string]string{n1.ID: "CIPHER-1b"})
	if err != nil || upd.Label != "renamed" || string(upd.Meta) != `{"provider":"anthropic"}` || len(upd.PendingNodes) != 1 {
		t.Fatalf("update = %+v, %v", upd, err)
	}
	nodes, err := s.DeleteSecret(ctx, a.ID, sec.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("delete = %v, %v", nodes, err)
	}
	if has, _ := s.HasAckedModel(ctx, a.ID); has {
		t.Fatal("deleted secret still counts")
	}
}

func TestSecrets_DeleteNodeDropsPendingCiphertext(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, _ := twoUsers(t, s)
	n, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n", Status: contracts.NodeStatusOnline, PubKey: "pk"})
	if _, err := s.CreateSecret(ctx, contracts.Secret{UserID: a.ID, Kind: "env", Label: "site", Meta: json.RawMessage(`{"site_url":"https://x"}`)}, map[string]string{n.ID: "CIPHER"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, a.ID, n.ID); err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := s.control.QueryRow(`SELECT COUNT(*) FROM secret_nodes`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("secret_nodes rows after node delete = %d (%v)", cnt, err)
	}
}

func TestTasks_TransitionsAndIsolation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := twoUsers(t, s)
	tk, err := s.CreateTask(ctx, contracts.Task{UserID: a.ID, ThreadID: "th", NodeID: "n", Title: "t", Mode: "fast", Model: "m"})
	if err != nil || tk.Status != contracts.TaskQueued {
		t.Fatalf("task = %+v, %v", tk, err)
	}
	if _, err := s.GetTask(ctx, b.ID, tk.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B read A's task: %v", err)
	}
	set := func(st string) (contracts.Task, error) {
		return s.UpdateTask(ctx, a.ID, tk.ID, contracts.TaskPatch{Status: &st})
	}
	if _, err := s.UpdateTask(ctx, b.ID, tk.ID, contracts.TaskPatch{Status: ptr(contracts.TaskRunning)}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B updated A's task: %v", err)
	}
	for _, st := range []string{contracts.TaskRunning, contracts.TaskWaiting, contracts.TaskRunning} {
		if _, err := set(st); err != nil {
			t.Fatalf("-> %s: %v", st, err)
		}
	}
	steps := 3
	now := time.Now().UTC()
	done := contracts.TaskDone
	u, err := s.UpdateTask(ctx, a.ID, tk.ID, contracts.TaskPatch{Status: &done, StepsDone: &steps, FinishedAt: &now})
	if err != nil || u.Status != done || u.StepsDone != 3 || u.FinishedAt.IsZero() {
		t.Fatalf("finish = %+v, %v", u, err)
	}
	for _, st := range []string{contracts.TaskRunning, contracts.TaskQueued, contracts.TaskFailed} {
		if _, err := set(st); !errors.Is(err, contracts.ErrInvalidTransition) {
			t.Fatalf("done -> %s allowed: %v", st, err)
		}
	}
	if _, err := set(contracts.TaskDone); err != nil {
		t.Fatalf("idempotent same-state update rejected: %v", err)
	}
	more := 9
	if u, _ := s.UpdateTask(ctx, a.ID, tk.ID, contracts.TaskPatch{StepsDone: &more}); u.StepsDone != 3 {
		t.Fatalf("terminal task bookkeeping changed: %+v", u)
	}

	tk2, _ := s.CreateTask(ctx, contracts.Task{UserID: a.ID, ThreadID: "th", NodeID: "n", Status: contracts.TaskRunning})
	if l, _ := s.ListTasks(ctx, a.ID, ""); len(l) != 2 {
		t.Fatalf("list = %d", len(l))
	}
	if l, _ := s.ListTasks(ctx, a.ID, contracts.TaskRunning); len(l) != 1 || l[0].ID != tk2.ID {
		t.Fatalf("running filter = %+v", l)
	}
	if l, _ := s.ListTasks(ctx, b.ID, ""); len(l) != 0 {
		t.Fatal("B sees A's tasks")
	}
}

func ptr[T any](v T) *T { return &v }

func TestTransitionTable(t *testing.T) {
	ok := [][2]string{
		{"queued", "running"}, {"queued", "waiting"}, {"queued", "failed"}, {"queued", "stopped"}, {"queued", "done"},
		{"running", "waiting"}, {"waiting", "running"}, {"running", "done"}, {"waiting", "stopped"}, {"running", "running"},
	}
	for _, c := range ok {
		if !contracts.ValidTransition(c[0], c[1]) {
			t.Errorf("%s -> %s should be valid", c[0], c[1])
		}
	}
	bad := [][2]string{
		{"running", "queued"}, {"waiting", "queued"}, {"done", "running"}, {"failed", "running"}, {"stopped", "queued"},
		{"done", "failed"}, {"bogus", "running"},
	}
	for _, c := range bad {
		if contracts.ValidTransition(c[0], c[1]) {
			t.Errorf("%s -> %s should be invalid", c[0], c[1])
		}
	}
}

func TestSchedulesAndRules(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := twoUsers(t, s)
	n, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n", Status: contracts.NodeStatusOnline})
	nB, _ := s.CreateNode(ctx, contracts.Node{UserID: b.ID, Name: "nb", Status: contracts.NodeStatusOnline})

	if err := s.ReplaceSchedules(ctx, a.ID, nB.ID, []contracts.Schedule{{ID: "s1"}}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("A wrote schedules for B's node: %v", err)
	}
	next := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if err := s.ReplaceSchedules(ctx, a.ID, n.ID, []contracts.Schedule{
		{ID: "s1", Name: "nightly", Cron: "0 3 * * *", Enabled: true, NextRun: next, LastStatus: "ok"},
		{ID: "s2", Name: "weekly", Cron: "0 4 * * 1"},
	}); err != nil {
		t.Fatal(err)
	}
	l, _ := s.ListSchedules(ctx, a.ID)
	if len(l) != 2 || !l[0].Enabled || !l[0].NextRun.Equal(next) || l[1].Enabled {
		t.Fatalf("schedules = %+v", l)
	}
	if l, _ := s.ListSchedules(ctx, b.ID); len(l) != 0 {
		t.Fatal("B sees A's schedules")
	}
	if err := s.SetScheduleEnabled(ctx, b.ID, "s1", false); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B toggled A's schedule: %v", err)
	}
	if err := s.SetScheduleEnabled(ctx, a.ID, "s2", true); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetSchedule(ctx, a.ID, "s2"); !g.Enabled {
		t.Fatal("not enabled")
	}
	_ = s.ReplaceSchedules(ctx, a.ID, n.ID, []contracts.Schedule{{ID: "s3"}})
	if l, _ := s.ListSchedules(ctx, a.ID); len(l) != 1 || l[0].ID != "s3" {
		t.Fatalf("replace did not swap the list: %+v", l)
	}

	if r, _ := s.GetRules(ctx, a.ID); len(r) != 0 {
		t.Fatalf("default rules = %v", r)
	}
	rules := []contracts.Rule{{ID: "r1", Action: "spend money", Mode: "ask"}, {ID: "r2", Action: "read files", Mode: "auto"}}
	if err := s.SaveRules(ctx, a.ID, rules); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetRules(ctx, a.ID)
	if len(got) != 2 || got[0] != rules[0] || got[1] != rules[1] {
		t.Fatalf("rules = %+v", got)
	}
	if r, _ := s.GetRules(ctx, b.ID); len(r) != 0 {
		t.Fatal("B sees A's rules")
	}
}

func TestGetThread(t *testing.T) {
	s := newVaultStore(t)
	ctx := context.Background()
	a, b := twoUsers(t, s)
	th, err := s.CreateThread(ctx, a.ID, contracts.Thread{Title: "x", NodeID: "n"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetThread(ctx, a.ID, th.ID)
	if err != nil || got.Title != "x" || got.NodeID != "n" {
		t.Fatalf("thread = %+v, %v", got, err)
	}
	if _, err := s.GetThread(ctx, b.ID, th.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B read A's thread: %v", err)
	}
}

func TestNodes_Janitor(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, _ := twoUsers(t, s)
	now := time.Now()
	old, recent := now.Add(-time.Hour), now.Add(-time.Second)

	stale, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "stale", Status: contracts.NodeStatusOnline, LastSeen: old})
	fresh, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "fresh", Status: contracts.NodeStatusOnline, LastSeen: recent})
	never, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "never", Status: contracts.NodeStatusUpdating})
	gone, _ := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "gone", Status: contracts.NodeStatusOffline, LastSeen: old})

	n, err := s.MarkStaleNodesOffline(ctx, now.Add(-5*time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("MarkStaleNodesOffline = %d, %v; want 2", n, err)
	}
	want := map[string]string{stale.ID: contracts.NodeStatusOffline, fresh.ID: contracts.NodeStatusOnline,
		never.ID: contracts.NodeStatusOffline, gone.ID: contracts.NodeStatusOffline}
	for id, st := range want {
		got, err := s.GetNode(ctx, a.ID, id)
		if err != nil || got.Status != st {
			t.Fatalf("node %s status = %q (%v), want %q", id, got.Status, err, st)
		}
	}

	// Join tokens: only those expired before the cutoff go.
	if err := s.CreateJoinToken(ctx, a.ID, stale.ID, "expired", now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateJoinToken(ctx, a.ID, fresh.ID, "live", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateJoinToken(ctx, a.ID, never.ID, "recent-expired", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	n, err = s.PurgeExpiredJoinTokens(ctx, now.Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("PurgeExpiredJoinTokens = %d, %v; want 1", n, err)
	}
	if ok, _ := s.JoinTokenValid(ctx, "live", now); !ok {
		t.Fatal("live token was purged")
	}
}

func TestNew_DirPerms(t *testing.T) {
	dir := t.TempDir() + "/data"
	s, err := New(dir, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer s.(interface{ Close() error }).Close()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	for _, p := range []string{dir, dir + "/vaults"} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s perm = %v (%v), want 0700", p, fi.Mode().Perm(), err)
		}
	}
}
