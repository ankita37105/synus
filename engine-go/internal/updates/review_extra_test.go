package updates

import (
	"errors"
	"testing"
	"time"

	"github.com/synus/hub/internal/linkhub"
)

// A wave whose only new server failed (within the threshold) must not wait forever for
// that server to reach the new version: the soak then runs from the wave start.
func TestStateWaveWithOnlyToleratedFailuresStillAdvances(t *testing.T) {
	st, ns, now := waveRig(t, 4, 1) // 50% of 4 = canary + 1 wave server; 1 failure tolerated
	var waveNode string
	for i := range ns {
		if st.allows(ns[i].ID) && ns[i].ID != "n00" {
			waveNode = ns[i].ID
			ns[i].Agent, ns[i].FailedNew = "1.0", true
		}
	}
	if waveNode == "" {
		t.Fatal("setup: no wave server")
	}
	st.advance(in(now, ns...))
	if st.Phase != PhaseWave || len(st.FailedNodes) != 1 {
		t.Fatalf("phase=%s failed=%v", st.Phase, st.FailedNodes)
	}
	if st.advance(in(now+10, ns...)); st.Phase != PhaseOpen {
		t.Fatalf("tolerated failure stalled the wave: phase=%s first_new=%d", st.Phase, st.WaveFirstNew)
	}
}

// A healthy wave server that simply has not updated yet still holds the soak.
func TestStateWaveWaitsForPendingServer(t *testing.T) {
	st, ns, now := waveRig(t, 4, 1)
	if st.advance(in(now+1000, ns...)); st.Phase != PhaseWave {
		t.Fatalf("an online wave server that has not updated must hold the wave: %s", st.Phase)
	}
}

func TestHostOutcome(t *testing.T) {
	sha := shaOf("install-v2")
	j := &job{nodeID: "n1", component: ComponentHost, version: short(sha), sha: sha}
	raw := func(code, applied string) linkhub.Ack {
		b := `{"code":"` + code + `","sha256":"` + applied + `"}`
		return linkhub.Ack{Raw: []byte(b)}
	}
	cases := []struct {
		name          string
		ack           linkhub.Ack
		err           error
		ok, fail      bool
		retry         time.Duration
		lost, timeout bool
		quiet         bool // no user-facing message
	}{
		{name: "ok", ack: linkhub.Ack{OK: true, Raw: []byte(`{"sha256":"` + sha + `"}`)}, ok: true},
		{name: "failed", ack: raw(CodeHostFailed, shaOf("install-v1")), fail: true},
		{name: "refused", ack: raw(CodeHostRefused, ""), fail: true},
		{name: "backoff", ack: raw(CodeHostBackoff, ""), retry: hostBackoffRetry, quiet: true},
		{name: "busy", ack: raw("busy", ""), retry: hostRetryAfter, quiet: true},
		{name: "mismatch", ack: raw(CodeHostMismatch, ""), retry: hostRetryAfter, quiet: true},
		{name: "pending", ack: raw(CodeHostPending, ""), retry: hostRetryAfter, quiet: true},
		{name: "timeout", err: linkhub.ErrTimeout, fail: true, timeout: true},
		{name: "offline (link restarted)", err: errors.New("offline"), lost: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, failed, retry := hostOutcome(j, c.ack, c.err)
			if res.OK != c.ok || failed != c.fail || retry != c.retry || res.Lost != c.lost || res.TimedOut != c.timeout {
				t.Fatalf("res=%+v failed=%v retry=%s", res, failed, retry)
			}
			if (res.Message == "") != c.quiet {
				t.Fatalf("message %q (quiet=%v)", res.Message, c.quiet)
			}
			if res.Component != ComponentHost || res.Version != short(sha) {
				t.Fatalf("res=%+v", res)
			}
		})
	}
	// A malformed applied sha is not reported as the running installer.
	res, _, _ := hostOutcome(j, raw(CodeHostFailed, "not-a-sha"), nil)
	if res.Running != "" {
		t.Fatalf("running = %q", res.Running)
	}
}
