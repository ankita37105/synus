package orch

import (
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

const concurrencyErr = "HTTP 429: Concurrency limit exceeded for account, please retry later"

func setHelperLimits(t *testing.T, parallel int, delays []time.Duration) {
	t.Helper()
	oldP, oldD := HelperParallel, helperRetryDelays
	HelperParallel, helperRetryDelays = parallel, delays
	t.Cleanup(func() { HelperParallel, helperRetryDelays = oldP, oldD })
}

func (e *env) finishFailed(id, msg string) {
	e.t.Helper()
	st, now := contracts.TaskFailed, time.Now().UTC()
	tk, err := e.st.UpdateTask(e.ctx, e.user, id, contracts.TaskPatch{Status: &st, FinishedAt: &now, Error: &msg})
	if err != nil {
		e.t.Fatal(err)
	}
	e.o.TaskFinished(e.ctx, e.user, tk)
}

func runTaskIDs(t *testing.T, e *env, n contracts.Node) []string {
	t.Helper()
	var ids []string
	for _, raw := range e.link.of(n.ID, wire.FrameRun) {
		ids = append(ids, runOf(t, raw).TaskID)
	}
	return ids
}

func TestHelpers_QueueBeyondCapFIFO(t *testing.T) {
	setHelperLimits(t, 2, nil)
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	var kids []string
	for i := 0; i < 5; i++ {
		r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "helper " + string(rune('a'+i)), Target: a.ID})
		if !r.ok {
			t.Fatalf("helper %d refused: %+v", i, r)
		}
		kids = append(kids, r.ack.ChildTaskID)
	}
	if ids := runTaskIDs(t, e, a); len(ids) != 2 || ids[0] != kids[0] || ids[1] != kids[1] {
		t.Fatalf("started %v, want the first two of %v", ids, kids)
	}
	if st := e.task(kids[4]).Status; st != contracts.TaskQueued {
		t.Fatalf("waiting helper status = %q, want queued", st)
	}
	e.finish(kids[0], contracts.TaskDone)
	eventually(t, "third helper starts", func() bool { return len(runTaskIDs(t, e, a)) == 3 })
	if ids := runTaskIDs(t, e, a); ids[2] != kids[2] {
		t.Fatalf("started %v, the third helper must be next (FIFO)", ids)
	}
	e.finish(kids[1], contracts.TaskDone)
	e.finish(kids[2], contracts.TaskDone)
	eventually(t, "all start", func() bool { return len(runTaskIDs(t, e, a)) == 5 })
}

func TestHelpers_ProviderFailureRetriedNotFailed(t *testing.T) {
	setHelperLimits(t, 6, []time.Duration{5 * time.Millisecond, 5 * time.Millisecond})
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "scrape", Target: a.ID})
	if !r.ok {
		t.Fatalf("%+v", r)
	}
	orig := r.ack.ChildTaskID
	e.finishFailed(orig, concurrencyErr)
	eventually(t, "second run", func() bool { return len(runTaskIDs(t, e, a)) == 2 })
	second := runTaskIDs(t, e, a)[1]
	if second == orig {
		t.Fatal("the retry must be a new task")
	}
	if n := len(resultsFor(e, a)); n != 0 {
		t.Fatalf("%d results reported while the helper is being retried", n)
	}
	e.finish(second, contracts.TaskDone)
	eventually(t, "result", func() bool { return len(resultsFor(e, a)) == 1 })
	if got := resultsFor(e, a)[0]; got.Status != contracts.TaskDone || got.ChildTaskID != orig {
		t.Fatalf("result = %+v, want done under the original child id %s", got, orig)
	}
}

func TestHelpers_FailsOnlyAfterRetriesExhausted(t *testing.T) {
	setHelperLimits(t, 6, []time.Duration{5 * time.Millisecond, 5 * time.Millisecond})
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "scrape", Target: a.ID})
	for i := 1; i <= 3; i++ {
		i := i
		eventually(t, "run", func() bool { return len(runTaskIDs(t, e, a)) == i })
		e.finishFailed(runTaskIDs(t, e, a)[i-1], concurrencyErr)
	}
	eventually(t, "final failure", func() bool { return len(resultsFor(e, a)) == 1 })
	if got := resultsFor(e, a)[0]; got.Status != contracts.TaskFailed || got.ChildTaskID != r.ack.ChildTaskID {
		t.Fatalf("result = %+v", got)
	}
	if n := len(runTaskIDs(t, e, a)); n != 3 {
		t.Fatalf("%d runs, want 3 (one plus two retries)", n)
	}
}

func TestHelpers_RealFailureIsNotRetried(t *testing.T) {
	setHelperLimits(t, 6, []time.Duration{5 * time.Millisecond})
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "scrape", Target: a.ID})
	e.finishFailed(runTaskIDs(t, e, a)[0], "the script exited with status 2")
	eventually(t, "result", func() bool { return len(resultsFor(e, a)) == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := len(runTaskIDs(t, e, a)); n != 1 {
		t.Fatalf("%d runs, a task error must not be retried", n)
	}
}

func TestHelperRetryWait(t *testing.T) {
	setHelperLimits(t, 6, []time.Duration{20 * time.Second, 45 * time.Second})
	cases := []struct {
		msg  string
		n    int
		want time.Duration
	}{
		{concurrencyErr, 0, 20 * time.Second},
		{concurrencyErr, 5, 45 * time.Second},
		{"HTTP 429: rate limited. Retry-After: 120", 0, 120 * time.Second},
		{"HTTP 429: try again in 2 minutes", 0, 2 * time.Minute},
		{"HTTP 429: Retry-After: 3", 1, 45 * time.Second},
		{"HTTP 429: Retry-After: 99999", 0, helperRetryMaxWait},
	}
	for _, c := range cases {
		if got := helperRetryWait(c.msg, c.n); got != c.want {
			t.Errorf("helperRetryWait(%q, %d) = %v, want %v", c.msg, c.n, got, c.want)
		}
	}
}
