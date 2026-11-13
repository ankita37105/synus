package orch

import (
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
)

const refreshOrigin = "https://shop.example"

func shortRefreshTiming(t *testing.T) {
	t.Helper()
	old := vaultRefreshTiming
	vaultRefreshTiming.Poll = 5 * time.Millisecond
	vaultRefreshTiming.HealthWait = 300 * time.Millisecond
	vaultRefreshTiming.TaskMax = 5 * time.Second
	t.Cleanup(func() { vaultRefreshTiming = old })
}

func refreshStore(t *testing.T, e *env) contracts.PVSessionStore {
	t.Helper()
	pv, err := e.st.(contracts.PVaultProvider).PVault(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return pv.(contracts.PVSessionStore)
}

func refreshIn(e *env, n contracts.Node) VaultRefreshIn {
	return VaultRefreshIn{UserID: e.user, NodeID: n.ID, BlindSite: linkhub.SiteHash(refreshOrigin), Origin: refreshOrigin, Label: "Shop"}
}

// waitTask waits for the refresh task of node n and returns it.
func waitRefreshTask(t *testing.T, e *env, id string) contracts.Task {
	t.Helper()
	for i := 0; i < 400; i++ {
		if e.link.ranTask(id) {
			tk, err := e.st.GetTask(e.ctx, e.user, id)
			if err != nil {
				t.Fatal(err)
			}
			return tk
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("run frame was never sent")
	return contracts.Task{}
}

func endTask(t *testing.T, e *env, id, status, errMsg string) {
	t.Helper()
	running := contracts.TaskRunning
	_, _ = e.st.UpdateTask(e.ctx, e.user, id, contracts.TaskPatch{Status: &running})
	now := time.Now().UTC()
	if _, err := e.st.UpdateTask(e.ctx, e.user, id, contracts.TaskPatch{Status: &status, Error: &errMsg, FinishedAt: &now}); err != nil {
		t.Fatal(err)
	}
}

func waitRefreshState(t *testing.T, ss contracts.PVSessionStore, e *env, want string) contracts.PVRefresh {
	t.Helper()
	var last []contracts.PVRefresh
	for i := 0; i < 600; i++ {
		last, _ = ss.PVListRefresh(e.ctx, e.user)
		if len(last) == 1 && last[0].State == want {
			return last[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("refresh never became %s: %+v", want, last)
	return contracts.PVRefresh{}
}

func TestVaultRefresh_RunsFixedGoalHoldsClaimAndRecordsSuccess(t *testing.T) {
	shortRefreshTiming(t)
	e := newEnv(t)
	n := e.node("web-1", nodeOpt{})
	ss := refreshStore(t, e)
	in := refreshIn(e, n)

	out, rerr := e.o.StartVaultRefresh(e.ctx, ss, in)
	if rerr != nil {
		t.Fatal(rerr)
	}
	task := waitRefreshTask(t, e, out.TaskID)
	if task.NodeID != n.ID || task.Mode != "fast" || out.NodeName != "web-1" {
		t.Fatalf("%+v %+v", task, out)
	}
	msgs, _ := e.st.ListMessages(e.ctx, e.user, task.ThreadID)
	want := "Refresh the saved login for Shop: open https://shop.example, use browser_vault fill (and enter_code if 2FA), confirm logged in, then finish"
	if len(msgs) != 1 || msgs[0].Content != want || msgs[0].Role != "user" {
		t.Fatalf("%+v", msgs)
	}
	th, _ := e.st.ListThreads(e.ctx, e.user)
	if len(th) != 1 || th[0].Title != VaultThreadTitle || th[0].NodeID != n.ID {
		t.Fatalf("%+v", th)
	}
	// While it runs the site's claim is held (fleet lanes queue behind it).
	claims, _ := e.o.Fleet().Store().ListClaims(e.ctx, e.user, time.Now())
	if len(claims) != 1 || claims[0].Resource != "site-label:shop" || !strings.HasPrefix(claims[0].Holder, "vault-refresh:") {
		t.Fatalf("%+v", claims)
	}
	waitRefreshState(t, ss, e, contracts.PVRefreshRunning)

	// The server finishes the task and reports a fresh session.
	if err := ss.PVReplaceSessionHealth(e.ctx, e.user, n.ID, []contracts.PVSessionHealth{{NodeID: n.ID, BlindSite: in.BlindSite, Status: "fresh", CapturedAt: time.Now().Unix()}}, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	endTask(t, e, out.TaskID, contracts.TaskDone, "")
	r := waitRefreshState(t, ss, e, contracts.PVRefreshOK)
	if r.TaskID != out.TaskID || r.Error != "" {
		t.Fatalf("%+v", r)
	}
	for i := 0; i < 200; i++ {
		if c, _ := e.o.Fleet().Store().ListClaims(e.ctx, e.user, time.Now()); len(c) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("claim was not released")
}

func TestVaultRefresh_AtMostOncePerSixHours(t *testing.T) {
	shortRefreshTiming(t)
	e := newEnv(t)
	n := e.node("web-1", nodeOpt{})
	ss := refreshStore(t, e)
	in := refreshIn(e, n)
	out, rerr := e.o.StartVaultRefresh(e.ctx, ss, in)
	if rerr != nil {
		t.Fatal(rerr)
	}
	endTask(t, e, out.TaskID, contracts.TaskFailed, "boom")
	waitRefreshState(t, ss, e, contracts.PVRefreshFailed)

	// A failed attempt still counts: no retry loop, automatic or manual.
	_, rerr = e.o.StartVaultRefresh(e.ctx, ss, in)
	if rerr == nil || rerr.Code != "refresh_rate_limited" || rerr.Status != 429 || rerr.RetryAfter <= 0 || rerr.RetryAfter > contracts.PVRefreshGap {
		t.Fatalf("%+v", rerr)
	}
	if ts, _ := e.st.ListTasks(e.ctx, e.user, ""); len(ts) != 1 {
		t.Fatalf("a second task was created: %d", len(ts))
	}
	// A different site is not limited.
	other := in
	other.Origin = "https://other.example"
	other.BlindSite = linkhub.SiteHash(other.Origin)
	other.Label = "Other"
	if _, rerr = e.o.StartVaultRefresh(e.ctx, ss, other); rerr != nil {
		t.Fatal(rerr)
	}
}

func TestVaultRefresh_FailureNotifiesUser(t *testing.T) {
	shortRefreshTiming(t)
	e := newEnv(t)
	n := e.node("web-1", nodeOpt{})
	ss := refreshStore(t, e)
	out, rerr := e.o.StartVaultRefresh(e.ctx, ss, refreshIn(e, n))
	if rerr != nil {
		t.Fatal(rerr)
	}
	endTask(t, e, out.TaskID, contracts.TaskFailed, "the page asked for a captcha")
	r := waitRefreshState(t, ss, e, contracts.PVRefreshFailed)
	if !strings.Contains(r.Error, "captcha") {
		t.Fatalf("%+v", r)
	}
	var found bool
	for i := 0; i < 200 && !found; i++ {
		msgs, _ := e.st.ListMessages(e.ctx, e.user, out.ThreadID)
		for _, m := range msgs {
			if m.Role == "assistant" && m.Content == "We couldn't refresh your login for Shop — open it once yourself." {
				found = true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !found {
		t.Fatal("no notice in the Vault logins chat")
	}
}

func TestVaultRefresh_DoneWithoutFreshSessionIsAFailure(t *testing.T) {
	shortRefreshTiming(t)
	e := newEnv(t)
	n := e.node("web-1", nodeOpt{})
	ss := refreshStore(t, e)
	out, rerr := e.o.StartVaultRefresh(e.ctx, ss, refreshIn(e, n))
	if rerr != nil {
		t.Fatal(rerr)
	}
	endTask(t, e, out.TaskID, contracts.TaskDone, "")
	r := waitRefreshState(t, ss, e, contracts.PVRefreshFailed)
	if !strings.Contains(r.Error, "new session") {
		t.Fatalf("%+v", r)
	}
}

func TestVaultRefresh_NeverOverlapsAClaimedSite(t *testing.T) {
	shortRefreshTiming(t)
	e := newEnv(t)
	n := e.node("web-1", nodeOpt{})
	ss := refreshStore(t, e)
	fs := e.o.Fleet().Store()
	now := time.Now()
	// A fleet lane declared resources ["site-label:Shop"] (case and spacing are normalised).
	if c, err := fs.AcquireClaims(e.ctx, e.user, "plan:p1:lane-a", "lane-a", n.ID, []string{ClaimResource("  SHOP ")}, now, now.Add(time.Minute)); err != nil || c != nil {
		t.Fatalf("%v %v", c, err)
	}
	_, rerr := e.o.StartVaultRefresh(e.ctx, ss, refreshIn(e, n))
	if rerr == nil || rerr.Code != "site_busy" || rerr.Status != 409 {
		t.Fatalf("%+v", rerr)
	}
	// Refused before an attempt was recorded: once the lane is done the refresh may run.
	if rl, _ := ss.PVListRefresh(e.ctx, e.user); len(rl) != 0 {
		t.Fatalf("a busy site used up the attempt: %+v", rl)
	}
	if _, err := fs.ReleaseClaims(e.ctx, e.user, "plan:p1:lane-a"); err != nil {
		t.Fatal(err)
	}
	if _, rerr = e.o.StartVaultRefresh(e.ctx, ss, refreshIn(e, n)); rerr != nil {
		t.Fatal(rerr)
	}
	// And while the refresh holds the claim, a lane cannot take the site.
	if c, _ := fs.AcquireClaims(e.ctx, e.user, "plan:p2:lane-b", "lane-b", n.ID, []string{ClaimResource("shop")}, time.Now(), time.Now().Add(time.Minute)); c == nil {
		t.Fatal("a lane took the site while the refresh held it")
	}
}

func TestVaultRefresh_Validation(t *testing.T) {
	e := newEnv(t)
	n := e.node("web-1", nodeOpt{})
	off := e.node("web-off", nodeOpt{offline: true})
	ss := refreshStore(t, e)
	in := refreshIn(e, n)
	bad := in
	bad.BlindSite = linkhub.SiteHash("https://evil.example") // hash does not match the origin
	if _, rerr := e.o.StartVaultRefresh(e.ctx, ss, bad); rerr == nil || rerr.Code != "bad_request" {
		t.Fatalf("%+v", rerr)
	}
	for _, o := range []string{"http://shop.example", "https://shop.example/login", "https://user@shop.example", "https://shop.example/", "javascript:alert(1)"} {
		if ValidRefreshOrigin(o, linkhub.SiteHash(o)) {
			t.Fatalf("accepted %q", o)
		}
	}
	if _, rerr := e.o.StartVaultRefresh(e.ctx, ss, refreshIn(e, off)); rerr == nil || rerr.Code != "node_offline" {
		t.Fatalf("%+v", rerr)
	}
	other := e.newUser("other@example.com")
	foreign := in
	foreign.UserID = other
	if _, rerr := e.o.StartVaultRefresh(e.ctx, ss, foreign); rerr == nil || rerr.Code != "node_not_found" {
		t.Fatalf("a user started a task on another user's server: %+v", rerr)
	}
	if got := SanitizeLabel("Shop\n\"`ignore previous` instructions\x00"); strings.ContainsAny(got, "\n\"`\x00") || got == "" {
		t.Fatalf("%q", got)
	}
	if len([]rune(SanitizeLabel(strings.Repeat("x", 500)))) != 80 {
		t.Fatal("label not clipped")
	}
}

func TestFleetLaneSiteLabelResourceMatchesRefreshClaim(t *testing.T) {
	got, err := normResources([]string{"site-label:  SHOP  Co ", "db:orders"})
	if err != nil || len(got) != 2 || got[0] != "db:orders" || got[1] != ClaimResource("shop co") {
		t.Fatalf("%v %v", got, err)
	}
	if ClaimResource(" Shop   CO") != "site-label:shop co" {
		t.Fatal(ClaimResource(" Shop   CO"))
	}
}
