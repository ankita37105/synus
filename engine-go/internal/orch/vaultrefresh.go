package orch

// Background refresh of a saved login (Private Vault "keep me logged in"). When a saved site
// session has expired, the hub starts one low-key task on a server: open the site, let
// browser_vault fill the saved login (and the 2FA code), confirm it worked, finish. The task goal
// is fixed text; the label and origin come from the user's own vault (browser or server) and are
// sanitised. Safety rails:
//   - at most one attempt per site per 6 hours (pv_refresh, atomic), manual or automatic;
//   - the site's fleet claim `site-label:<label>` is taken for the run, so it never overlaps a
//     fleet lane (or another refresh) working on that site, and a lane that wants the site
//     queues behind it;
//   - a failed refresh (task failed or stopped, no fresh session afterwards) tells the user in
//     the "Vault logins" chat and is shown in the vault's Sessions tab.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// VaultThreadTitle is the per-server chat that holds background login refreshes.
const VaultThreadTitle = "Vault logins"

// vaultRefreshTiming is a variable so tests can shorten it.
var vaultRefreshTiming = struct {
	Poll       time.Duration // task status poll and claim heartbeat
	TaskMax    time.Duration // a refresh task still running after this is stopped
	HealthWait time.Duration // after the task ends, how long to wait for a fresh session report
}{Poll: 3 * time.Second, TaskMax: 15 * time.Minute, HealthWait: 90 * time.Second}

// VaultRefreshIn describes one refresh request. NodeID is the server that runs the task.
type VaultRefreshIn struct {
	UserID    string
	NodeID    string
	BlindSite string // node origin hash (linkhub.SiteHash(Origin))
	Origin    string // normalised https origin
	Label     string
}

// VaultRefreshOut is the started task.
type VaultRefreshOut struct {
	TaskID   string
	ThreadID string
	NodeID   string
	NodeName string
}

// RefreshError is a refusal with the HTTP status and code the handler answers with.
type RefreshError struct {
	Status     int
	Code       string
	Message    string
	RetryAfter int64 // seconds, refresh_rate_limited only
}

func (e *RefreshError) Error() string { return e.Code + ": " + e.Message }

func refErr(status int, code, msg string) *RefreshError {
	return &RefreshError{Status: status, Code: code, Message: msg}
}

// SanitizeLabel makes a vault label safe to embed in a task goal: single line, no control
// characters, at most 80 characters.
func SanitizeLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '`' || r == '"' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}

// ValidRefreshOrigin reports whether origin is a bare https origin whose node hash is blind.
func ValidRefreshOrigin(origin, blind string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Path == "/" || strings.HasSuffix(origin, "/") {
		return false
	}
	return linkhub.SiteHash(origin) == blind
}

// RefreshGoal is the fixed internal goal of a refresh task.
func RefreshGoal(label, origin string) string {
	return fmt.Sprintf("Refresh the saved login for %s: open %s, use browser_vault fill (and enter_code if 2FA), confirm logged in, then finish", label, origin)
}

// ClaimResource is the fleet claim key for a site label (lanes declare resources ["site-label:<label>"]).
func ClaimResource(label string) string {
	return "site-label:" + strings.ToLower(strings.Join(strings.Fields(label), " "))
}

// StartVaultRefresh starts the background refresh task on in.NodeID. It returns *RefreshError
// for every refusal (rate limit, site busy, server offline, no model key).
func (o *Orch) StartVaultRefresh(ctx context.Context, ss contracts.PVSessionStore, in VaultRefreshIn) (VaultRefreshOut, *RefreshError) {
	in.Label = SanitizeLabel(in.Label)
	if in.Label == "" || !ValidRefreshOrigin(in.Origin, in.BlindSite) {
		return VaultRefreshOut{}, refErr(http.StatusBadRequest, "bad_request", "label and origin must match the saved site")
	}
	node, err := o.st.GetNode(ctx, in.UserID, in.NodeID)
	if err != nil {
		return VaultRefreshOut{}, refErr(http.StatusNotFound, "node_not_found", "no such server")
	}
	if !o.link.IsOnline(node.ID) {
		return VaultRefreshOut{}, refErr(http.StatusConflict, "node_offline", "the server is offline")
	}

	// 1. the site's claim: a user (fleet) task working on it blocks the refresh, without using up the attempt
	holder := "vault-refresh:" + in.BlindSite
	var fs contracts.FleetStore
	if f := o.Fleet(); f != nil {
		fs = f.Store()
		ttl := f.ClaimTTL
		now := f.Now()
		busy, err := fs.AcquireClaims(ctx, in.UserID, holder, "Refresh "+in.Label, node.ID, []string{ClaimResource(in.Label)}, now, now.Add(ttl))
		if err != nil {
			return VaultRefreshOut{}, refErr(http.StatusInternalServerError, "internal", "could not check the site")
		}
		if busy != nil {
			return VaultRefreshOut{}, refErr(http.StatusConflict, "site_busy", "another task is using this site right now")
		}
	}
	release := func() {
		if fs != nil {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = fs.ReleaseClaims(bg, in.UserID, holder)
		}
	}

	// 2. at most one attempt per site per 6 h
	nowU := time.Now().Unix()
	ok, retry, err := ss.PVBeginRefresh(ctx, in.UserID, in.BlindSite, node.ID, nowU, contracts.PVRefreshGap)
	if err != nil {
		release()
		return VaultRefreshOut{}, refErr(http.StatusInternalServerError, "internal", "could not record the refresh")
	}
	if !ok {
		release()
		e := refErr(http.StatusTooManyRequests, "refresh_rate_limited", "this login was refreshed recently")
		e.RetryAfter = retry
		return VaultRefreshOut{}, e
	}
	fail := func(e *RefreshError) (VaultRefreshOut, *RefreshError) {
		_ = ss.PVFinishRefresh(ctx, in.UserID, in.BlindSite, "", contracts.PVRefreshFailed, e.Message, time.Now().Unix())
		release()
		return VaultRefreshOut{}, e
	}

	// 3. thread + message + task, launched like a chat message
	th, err := o.vaultThread(ctx, in.UserID, node)
	if err != nil {
		return fail(refErr(http.StatusInternalServerError, "internal", "could not open the Vault logins chat"))
	}
	res, rerr := o.ResolveServer(ctx, ResolveIn{UserID: in.UserID, NodeID: node.ID, ThreadNodeID: th.NodeID, ThreadID: th.ID})
	if rerr != nil {
		var oe *Error
		if errors.As(rerr, &oe) {
			return fail(refErr(oe.Status, oe.Code, oe.Message))
		}
		return fail(refErr(http.StatusInternalServerError, "internal", "could not choose a model"))
	}
	goal := RefreshGoal(in.Label, in.Origin)
	task, err := o.st.CreateTask(ctx, contracts.Task{
		UserID: in.UserID, ID: newTaskID(), ThreadID: th.ID, NodeID: node.ID, Title: TaskTitle(goal),
		Status: contracts.TaskQueued, Mode: "fast", Model: res.Model, ModelSecretID: res.Secret.ID,
		BotID: th.BotID, Origin: contracts.OriginTrigger, // the hub asked for it (a saved login expired)
	})
	if err != nil {
		return fail(refErr(http.StatusInternalServerError, "internal", "could not create the task"))
	}
	// The hub wrote this goal (a saved login expired), not the user.
	msg := contracts.Message{ID: randomHex(16), ThreadID: th.ID, Role: "user", Content: goal, TaskID: task.ID, CreatedAt: time.Now().UTC(), AuthorKind: contracts.AuthorSystem}
	if err := o.st.SaveMessage(ctx, in.UserID, msg); err != nil {
		o.Fail(in.UserID, task, "could not save the message")
		return fail(refErr(http.StatusInternalServerError, "internal", "could not save the message"))
	}
	o.link.Emit(ctx, in.UserID, th.ID, wire.KindMessage, wire.MessageOf(msg))
	o.link.Emit(ctx, in.UserID, th.ID, wire.KindTaskUpdate, wire.TaskOf(task))
	if _, err := o.Launch(ctx, task); err != nil {
		e := refErr(http.StatusConflict, "node_offline", failMessage(err))
		o.notifyRefreshFailed(in, th.ID, task.ID)
		return fail(e)
	}
	_ = ss.PVFinishRefresh(ctx, in.UserID, in.BlindSite, task.ID, contracts.PVRefreshRunning, "", time.Now().Unix())
	go o.watchVaultRefresh(ss, in, th.ID, task.ID, nowU, release)
	return VaultRefreshOut{TaskID: task.ID, ThreadID: th.ID, NodeID: node.ID, NodeName: node.Name}, nil
}

// vaultThread finds or creates the server's "Vault logins" chat.
func (o *Orch) vaultThread(ctx context.Context, userID string, node contracts.Node) (contracts.Thread, error) {
	list, err := o.st.ListThreads(ctx, userID)
	if err != nil {
		return contracts.Thread{}, err
	}
	for _, t := range list {
		if t.NodeID == node.ID && t.Title == VaultThreadTitle && t.ProjectID == "" {
			return t, nil
		}
	}
	return o.st.CreateThread(ctx, userID, contracts.Thread{Title: VaultThreadTitle, NodeID: node.ID})
}

// watchVaultRefresh follows the task to its end, keeps the claim alive, and records the outcome.
func (o *Orch) watchVaultRefresh(ss contracts.PVSessionStore, in VaultRefreshIn, threadID, taskID string, startedAt int64, release func()) {
	defer release()
	ctx := o.ctx
	tm := vaultRefreshTiming
	deadline := time.Now().Add(tm.TaskMax)
	finish := func(state, errText string) {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = ss.PVFinishRefresh(bg, in.UserID, in.BlindSite, taskID, state, errText, time.Now().Unix())
		if state == contracts.PVRefreshFailed {
			o.notifyRefreshFailed(in, threadID, taskID)
		}
	}
	sleep := func(d time.Duration) bool {
		select {
		case <-time.After(d):
			return true
		case <-ctx.Done():
			return false
		}
	}
	var final contracts.Task
	for {
		t, err := o.st.GetTask(ctx, in.UserID, taskID)
		if err == nil && contracts.TaskTerminal(t.Status) {
			final = t
			break
		}
		if time.Now().After(deadline) {
			if err == nil {
				o.stopRunning(ctx, in, t)
			}
			finish(contracts.PVRefreshFailed, "the refresh took too long")
			return
		}
		if f := o.Fleet(); f != nil {
			f.hold(ctx, in.UserID, &laneRun{holder: "vault-refresh:" + in.BlindSite})
		}
		if !sleep(tm.Poll) {
			return
		}
	}
	if final.Status != contracts.TaskDone {
		msg := "the refresh task did not finish"
		if final.Error != "" {
			msg = clip(final.Error, 200)
		}
		finish(contracts.PVRefreshFailed, msg)
		return
	}
	// The task says it is done: the server's next health report must show a live session.
	until := time.Now().Add(tm.HealthWait)
	for {
		rows, err := ss.PVListSessionHealth(ctx, in.UserID)
		if err == nil {
			for _, r := range rows {
				if r.BlindSite == in.BlindSite && r.NodeID == in.NodeID && r.UpdatedAt >= startedAt && r.Status != contracts.PVSessExpired {
					finish(contracts.PVRefreshOK, "")
					return
				}
			}
		}
		if time.Now().After(until) {
			finish(contracts.PVRefreshFailed, "the login did not produce a new session")
			return
		}
		if !sleep(tm.Poll) {
			return
		}
	}
}

// stopRunning asks the task's server to stop it (best effort).
func (o *Orch) stopRunning(ctx context.Context, in VaultRefreshIn, t contracts.Task) {
	_ = o.link.Send(ctx, in.NodeID, wire.FrameStop, wire.StopData{TaskID: t.ID})
}

// notifyRefreshFailed puts the plain-language notice in the Vault logins chat.
func (o *Orch) notifyRefreshFailed(in VaultRefreshIn, threadID, taskID string) {
	bg, cancel := context.WithTimeout(context.WithoutCancel(o.ctx), 10*time.Second)
	defer cancel()
	msg := contracts.Message{
		ID: randomHex(16), ThreadID: threadID, Role: "assistant", TaskID: taskID, CreatedAt: time.Now().UTC(),
		AuthorKind: contracts.AuthorBot,
		Content: fmt.Sprintf("We couldn't refresh your login for %s — open it once yourself.", in.Label),
	}
	if err := o.st.SaveMessage(bg, in.UserID, msg); err != nil {
		log.Printf("orch: vault refresh notice: %v", err)
		return
	}
	o.link.Emit(bg, in.UserID, threadID, wire.KindMessage, wire.MessageOf(msg))
}
