package orch

// failures.go: how a mission waits after failed cycles. A used-up daily quota
// waits for the reset (not 30 minutes, over and over); a streak of provider
// failures backs off 15, 30, then 60 minutes. The owner gets one notice per wait.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

const (
	quotaResetGrace   = 2 * time.Minute // wake this long after 00:00 UTC
	providerStreakMin = 3               // consecutive provider failures before the long backoff
)

var providerBackoff = []time.Duration{15 * time.Minute, 30 * time.Minute, 60 * time.Minute}

// failStreak is the in-memory failure state of one mission thread (lost on a hub restart).
type failStreak struct {
	providerFails int       // consecutive non-quota provider failures
	lastNotice    string // the last notice shown (not repeated)
}

// providerFailure reports a failed run whose error came from the model
// provider (unresponsive, overloaded, 5xx, rate limited), not from the task.
func providerFailure(msg string) bool {
	m := strings.ToLower(msg)
	if m == "" || quotaFailure(msg) {
		return false
	}
	for _, p := range []string{"unresponsive", "stale", "http 5", "http 429", "overloaded", "rate limit", "bad gateway",
		"service unavailable", "timed out", "timeout", "provider", "empty response", "no response"} {
		if strings.Contains(m, p) {
			return true
		}
	}
	return false
}

// quotaWake is when a used-up daily quota is back: 00:00 UTC (+2 min) of the
// day the failure happened if that is still ahead (just after midnight), else
// of the next day.
func quotaWake(now time.Time) time.Time {
	u := now.UTC()
	day := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	if w := day.Add(quotaResetGrace); w.After(u) {
		return w
	}
	return day.AddDate(0, 0, 1).Add(quotaResetGrace)
}

// noteCycleOutcome counts the finished cycle into the thread's streak and returns it
// (a snapshot): a done cycle clears it, a provider failure extends it.
func (o *Orch) noteCycleOutcome(t contracts.Task) failStreak {
	rt := o.mrt()
	key := threadKey(t.UserID, t.ThreadID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.fails == nil {
		rt.fails = map[string]*failStreak{}
	}
	st := rt.fails[key]
	if st == nil {
		st = &failStreak{}
		rt.fails[key] = st
	}
	switch {
	case t.Status == contracts.TaskDone:
		st.providerFails, st.lastNotice = 0, ""
	case t.Status == contracts.TaskFailed && providerFailure(t.Error):
		st.providerFails++
	}
	return *st
}

// failureWake is the earliest next cycle after a failed one, and the notice
// to show ("" = none). noAlt: a quota failure with no other usable key.
func failureWake(now time.Time, errMsg string, noAlt bool, st failStreak) (time.Time, string) {
	switch {
	case quotaFailure(errMsg) && noAlt:
		w := quotaWake(now)
		return w, fmt.Sprintf("Paused until %s UTC: your model key hit its daily limit. Add another key to continue now.", w.UTC().Format("15:04"))
	case quotaFailure(errMsg):
		return now.Add(missionMaxWait), "" // another key may work; Auto re-picks it next cycle
	case providerFailure(errMsg) && st.providerFails >= providerStreakMin:
		i := st.providerFails - providerStreakMin
		if i >= len(providerBackoff) {
			i = len(providerBackoff) - 1
		}
		w := now.Add(providerBackoff[i])
		if st.providerFails == providerStreakMin {
			return w, fmt.Sprintf("The model provider keeps failing; this mission waits %d min and retries (then waits longer).", int(providerBackoff[i].Minutes()))
		}
		return w, ""
	}
	return time.Time{}, ""
}

// otherKeyUsable: an Auto mission has another hub-stored key that is not cooling.
func (o *Orch) otherKeyUsable(ctx context.Context, userID string, t contracts.Task) bool {
	m, err := o.st.GetMission(ctx, userID, t.ThreadID)
	if err != nil || !m.Auto {
		return false
	}
	cool := o.autoCoolingFn()
	for _, c := range o.AutoFailover(ctx, userID, t.NodeID, "") {
		if c.SecretID == t.ModelSecretID {
			continue
		}
		if cool == nil || !cool(c.SecretID, c.Model) {
			return true
		}
	}
	return false
}

// noteMission tells the owner once per distinct wait (a node_status log line, like the update notices).
func (o *Orch) noteMission(ctx context.Context, userID, threadID, nodeID, line string) {
	rt := o.mrt()
	key := threadKey(userID, threadID)
	rt.mu.Lock()
	st := rt.fails[key]
	if st == nil {
		rt.mu.Unlock()
		return
	}
	// One notice per streak step / reset: the text itself is the identity.
	if st.lastNotice == line {
		rt.mu.Unlock()
		return
	}
	st.lastNotice = line
	rt.mu.Unlock()
	n, err := o.st.GetNode(ctx, userID, nodeID)
	if err != nil {
		return
	}
	o.link.Emit(ctx, userID, "", wire.KindNodeStatus, map[string]any{"node": wire.NodeOf(n), "log_line": line, "thread_id": threadID})
}
