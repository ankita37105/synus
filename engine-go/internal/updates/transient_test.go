package updates

import (
	"testing"

	"github.com/synus/hub/internal/linkhub"
)

// Seen live: right after a hub redeploy the proxy answered 503 to the canary's download, the
// node nacked download_failed, and the hub paused the whole rollout. A download_failed nack is
// retried (nothing changed on the node), a few times, before the version counts as failed.
func TestDownloadFailedIsRetriedBeforeCountingAsFailure(t *testing.T) {
	r := newRig(t, 5)
	info := linkhub.HelloInfo{AgentVersion: "1.0"}
	nack := linkhub.Ack{Raw: []byte(`{"code":"download_failed"}`)}
	for i := 1; i <= maxTransientRetries; i++ {
		r.s.Hello("u", "n", info)
		if countFor(r.l, "n") != i {
			t.Fatalf("attempt %d not sent: %d frames", i, countFor(r.l, "n"))
		}
		r.l.last("n").done(nack, nil)
		if r.s.Failed("n", "agent", "2.0") {
			t.Fatalf("transient download failure %d counted as a failed version", i)
		}
	}
	r.s.Hello("u", "n", info)
	r.l.last("n").done(nack, nil)
	if !r.s.Failed("n", "agent", "2.0") {
		t.Fatal("a download that keeps failing must eventually count as failed")
	}
}
