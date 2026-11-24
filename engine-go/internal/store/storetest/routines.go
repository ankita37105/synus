package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// RoutinesStore is what the routines suite needs: the full store plus
// RoutineStore, BotUsageStore and the legacy LLMUsageStore.
type RoutinesStore interface {
	contracts.Store
	contracts.RoutineStore
	contracts.BotUsageStore
	contracts.LLMUsageStore
}

// RunRoutines runs the Phase 2 suite (routines, runs, triggers, trigger events,
// per-bot usage, Message.Meta) against st (three shared users, see below).
func RunRoutines(t *testing.T, st RoutinesStore) {
	// Opening a user's vault is slow, so the suite shares three users; the
	// subtests that count rows per user (CRUD, Triggers) run before anything
	// else touches theirs.
	mk := func(n string) string {
		u, err := st.CreateUser(context.Background(), fmt.Sprintf("r%s-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	a, b, c := mk("a"), mk("b"), mk("c")
	t.Run("RoutineCRUD", func(t *testing.T) { routineCRUD(t, st, a, b) })
	t.Run("Triggers", func(t *testing.T) { routineTriggers(t, st, c, b) })
	t.Run("DueAndClaim", func(t *testing.T) { routineDue(t, st, a) })
	t.Run("ClaimRace", func(t *testing.T) { routineClaimRace(t, st, a) })
	t.Run("RunLifecycle", func(t *testing.T) { routineRuns(t, st, a, b) })
	t.Run("FinishRace", func(t *testing.T) { routineFinishRace(t, st, a) })
	t.Run("EventDedupe", func(t *testing.T) { triggerDedupe(t, st, a) })
	t.Run("DedupeRace", func(t *testing.T) { triggerDedupeRace(t, st, a) })
	t.Run("CascadeOnDelete", func(t *testing.T) { routineCascade(t, st, a) })
	t.Run("BotUsage", func(t *testing.T) { botUsage(t, st, b, c) })
	t.Run("MessageMeta", func(t *testing.T) { messageMeta(t, st, a) })
}

func mustRoutine(t *testing.T, st RoutinesStore, r contracts.Routine) contracts.Routine {
	t.Helper()
	out, err := st.CreateRoutine(context.Background(), r)
	if err != nil {
		t.Fatalf("CreateRoutine(%q): %v", r.Name, err)
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func routineCRUD(t *testing.T, st RoutinesStore, a, b string) {
	ctx := context.Background()
	r := mustRoutine(t, st, contracts.Routine{
		UserID: a, BotID: "bot1", Name: "Morning brief", Instruction: "Summarize the news",
		Schedules: []contracts.RoutineSchedule{{Cron: "0 8 * * *", TZ: "Europe/Berlin"}, {Cron: "0 18 * * 1-5"}},
		Enabled:   true, NextRunAt: 1000,
	})
	if r.ID == "" || r.CreatedAt == 0 || r.UpdatedAt == 0 || r.CreatedBy != contracts.RoutineByUser {
		t.Fatalf("create defaults: %+v", r)
	}
	got, err := st.GetRoutine(ctx, a, r.ID)
	if err != nil {
		t.Fatalf("GetRoutine: %v", err)
	}
	if got.Name != "Morning brief" || got.BotID != "bot1" || !got.Enabled || got.NextRunAt != 1000 ||
		len(got.Schedules) != 2 || got.Schedules[0].TZ != "Europe/Berlin" || got.Schedules[1].Cron != "0 18 * * 1-5" {
		t.Fatalf("round trip: %+v", got)
	}
	// Another user cannot see it.
	if _, err := st.GetRoutine(ctx, b, r.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("other user get: %v", err)
	}
	// No schedules reads back as an empty, non-nil slice.
	bare := mustRoutine(t, st, contracts.Routine{UserID: a, BotID: "bot2", Name: "bare", CreatedBy: contracts.RoutineByBot, CreatedTaskID: "task9"})
	bareGot, err := st.GetRoutine(ctx, a, bare.ID)
	if err != nil || bareGot.Schedules == nil || len(bareGot.Schedules) != 0 || bareGot.Enabled ||
		bareGot.CreatedBy != contracts.RoutineByBot || bareGot.CreatedTaskID != "task9" {
		t.Fatalf("bare routine: %+v %v", bareGot, err)
	}
	// Clipping.
	long := mustRoutine(t, st, contracts.Routine{UserID: a, BotID: "bot2",
		Name:        strings.Repeat("n", contracts.MaxRoutineName+50),
		Instruction: strings.Repeat("i", contracts.MaxRoutineInstruction+50)})
	longGot, _ := st.GetRoutine(ctx, a, long.ID)
	if len(longGot.Name) != contracts.MaxRoutineName || len(longGot.Instruction) != contracts.MaxRoutineInstruction {
		t.Fatalf("clip: name %d instruction %d", len(longGot.Name), len(longGot.Instruction))
	}

	// List by bot, oldest first.
	all, err := st.ListRoutines(ctx, a, "")
	if err != nil || len(all) != 3 || all[0].ID != r.ID {
		t.Fatalf("ListRoutines all: %d %v", len(all), err)
	}
	byBot, err := st.ListRoutines(ctx, a, "bot2")
	if err != nil || len(byBot) != 2 {
		t.Fatalf("ListRoutines bot2: %d %v", len(byBot), err)
	}
	if other, _ := st.ListRoutines(ctx, b, ""); len(other) != 0 {
		t.Fatalf("other user lists %d", len(other))
	}

	// Patch.
	time.Sleep(2 * time.Millisecond)
	up, err := st.UpdateRoutine(ctx, a, r.ID, contracts.RoutinePatch{
		Name: ptr("Evening brief"), Instruction: ptr("Summarize the day"),
		Schedules: ptr([]contracts.RoutineSchedule{{Cron: "0 20 * * *"}}), Enabled: ptr(false),
		ThreadID: ptr("hidden-thread"), NextRunAt: ptr(int64(5000)), LastRunAt: ptr(int64(900)),
	})
	if err != nil {
		t.Fatalf("UpdateRoutine: %v", err)
	}
	if up.Name != "Evening brief" || up.Instruction != "Summarize the day" || up.Enabled || up.ThreadID != "hidden-thread" ||
		up.NextRunAt != 5000 || up.LastRunAt != 900 || len(up.Schedules) != 1 || up.Schedules[0].Cron != "0 20 * * *" ||
		up.UpdatedAt <= r.UpdatedAt || up.CreatedAt != r.CreatedAt {
		t.Fatalf("patched: %+v (created %+v)", up, r)
	}
	// An empty patch keeps everything.
	same, err := st.UpdateRoutine(ctx, a, r.ID, contracts.RoutinePatch{})
	if err != nil || same.Name != "Evening brief" || same.NextRunAt != 5000 {
		t.Fatalf("empty patch: %+v %v", same, err)
	}
	// Clearing schedules.
	cleared, err := st.UpdateRoutine(ctx, a, r.ID, contracts.RoutinePatch{Schedules: ptr([]contracts.RoutineSchedule{})})
	if err != nil || cleared.Schedules == nil || len(cleared.Schedules) != 0 {
		t.Fatalf("clear schedules: %+v %v", cleared, err)
	}
	if _, err := st.UpdateRoutine(ctx, b, r.ID, contracts.RoutinePatch{Name: ptr("x")}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("other user update: %v", err)
	}
	if _, err := st.UpdateRoutine(ctx, a, "missing", contracts.RoutinePatch{Name: ptr("x")}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}

	// Delete.
	if err := st.DeleteRoutine(ctx, b, r.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("other user delete: %v", err)
	}
	if err := st.DeleteRoutine(ctx, a, r.ID); err != nil {
		t.Fatalf("DeleteRoutine: %v", err)
	}
	if _, err := st.GetRoutine(ctx, a, r.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("get after delete: %v", err)
	}
	if err := st.DeleteRoutine(ctx, a, r.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func routineDue(t *testing.T, st RoutinesStore, u string) {
	ctx := context.Background()
	// Far-away base so other tests' rows (shared database) do not interfere with
	// the "everything due" checks: we filter the result to this user's routines.
	const base = int64(1_000_000_000_000)
	mk := func(name string, next int64, enabled bool) contracts.Routine {
		return mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: name, Enabled: enabled, NextRunAt: next})
	}
	r3 := mk("r3", base+300, true)
	r1 := mk("r1", base+100, true)
	r2 := mk("r2", base+200, true)
	off := mk("off", base+50, false)
	never := mk("never", 0, true)
	future := mk("future", base+9000, true)

	mine := func(rs []contracts.Routine) []string {
		var ids []string
		for _, r := range rs {
			if r.UserID == u {
				ids = append(ids, r.Name)
			}
		}
		return ids
	}
	due, err := st.DueRoutines(ctx, base+1000, 1000)
	if err != nil {
		t.Fatalf("DueRoutines: %v", err)
	}
	if got := strings.Join(mine(due), ","); got != "r1,r2,r3" {
		t.Fatalf("due order/filter: %q (disabled, unscheduled and future must be excluded)", got)
	}
	// Boundary: next_run_at == now is due.
	due, _ = st.DueRoutines(ctx, base+100, 1000)
	if got := strings.Join(mine(due), ","); got != "r1" {
		t.Fatalf("due at boundary: %q", got)
	}
	// Limit is applied to the global ordering: with a limit of 1 we get the
	// oldest due row overall (which may belong to another user's test), so only
	// check the size.
	one, _ := st.DueRoutines(ctx, base+1000, 1)
	if len(one) != 1 {
		t.Fatalf("limit 1 returned %d", len(one))
	}
	_ = off
	_ = never
	_ = future

	// Claim moves next_run_at and nothing else.
	ok, err := st.ClaimRoutine(ctx, u, r1.ID, base+100, base+5000)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	got, _ := st.GetRoutine(ctx, u, r1.ID)
	if got.NextRunAt != base+5000 || got.Name != "r1" || got.UpdatedAt != r1.UpdatedAt {
		t.Fatalf("after claim: %+v", got)
	}
	if ok, _ := st.ClaimRoutine(ctx, u, r1.ID, base+100, base+7000); ok {
		t.Fatal("claim with a stale seen value must lose")
	}
	// A disabled routine cannot be claimed; neither can a missing one.
	if ok, _ := st.ClaimRoutine(ctx, u, off.ID, base+50, base+60); ok {
		t.Fatal("claim of a disabled routine must lose")
	}
	if ok, err := st.ClaimRoutine(ctx, u, "missing", 1, 2); ok || err != nil {
		t.Fatalf("claim missing: %v %v", ok, err)
	}
	_ = r2
	_ = r3
}

func routineClaimRace(t *testing.T, st RoutinesStore, u string) {
	ctx := context.Background()
	r := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "race", Enabled: true, NextRunAt: 777})
	const n = 16
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ok, err := st.ClaimRoutine(ctx, u, r.ID, 777, int64(10_000+i))
			if err != nil {
				errs <- err
				return
			}
			if ok {
				wins.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("ClaimRoutine: %v", err)
	}
	if wins.Load() != 1 {
		t.Fatalf("%d claim winners, want exactly 1", wins.Load())
	}
	got, _ := st.GetRoutine(ctx, u, r.ID)
	if got.NextRunAt < 10_000 || got.NextRunAt >= 10_000+n {
		t.Fatalf("next_run_at after race: %d", got.NextRunAt)
	}
}

func routineRuns(t *testing.T, st RoutinesStore, u, other string) {
	ctx := context.Background()
	r := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "runs", Enabled: true})

	run1, err := st.CreateRoutineRun(ctx, contracts.RoutineRun{
		RoutineID: r.ID, UserID: u, BotID: "b", Kind: contracts.RunKindScheduled, ScheduledFor: 1234, StartedAt: 1_000})
	if err != nil {
		t.Fatalf("CreateRoutineRun: %v", err)
	}
	if run1.ID == "" || run1.State != contracts.RunStateRunning || run1.Outcome != "" {
		t.Fatalf("run defaults: %+v", run1)
	}
	// A skip is created already done.
	skip, err := st.CreateRoutineRun(ctx, contracts.RoutineRun{
		RoutineID: r.ID, UserID: u, BotID: "b", Kind: contracts.RunKindScheduled, StartedAt: 2_000,
		Outcome: contracts.OutcomeSkipped, Summary: "Server laptop is offline"})
	if err != nil || skip.State != contracts.RunStateDone || skip.TaskID != "" {
		t.Fatalf("skip run: %+v %v", skip, err)
	}
	if got, _ := st.GetRoutineRun(ctx, u, skip.ID); got.Outcome != contracts.OutcomeSkipped || got.Summary != "Server laptop is offline" ||
		got.State != contracts.RunStateDone {
		t.Fatalf("skip read back: %+v", got)
	}
	run3, _ := st.CreateRoutineRun(ctx, contracts.RoutineRun{
		RoutineID: r.ID, UserID: u, BotID: "b", Kind: contracts.RunKindTest, StartedAt: 3_000})

	// RoutineRunByTask + SetRoutineRunTask.
	if _, err := st.RoutineRunByTask(ctx, u, "task-1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("by task before set: %v", err)
	}
	if err := st.SetRoutineRunTask(ctx, u, run1.ID, "task-1"); err != nil {
		t.Fatalf("SetRoutineRunTask: %v", err)
	}
	if err := st.SetRoutineRunTask(ctx, other, run1.ID, "task-x"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("other user set task: %v", err)
	}
	if err := st.SetRoutineRunTask(ctx, u, "missing", "t"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("set task missing: %v", err)
	}
	byTask, err := st.RoutineRunByTask(ctx, u, "task-1")
	if err != nil || byTask.ID != run1.ID {
		t.Fatalf("RoutineRunByTask: %+v %v", byTask, err)
	}
	if _, err := st.RoutineRunByTask(ctx, other, "task-1"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("by task other user: %v", err)
	}
	if _, err := st.GetRoutineRun(ctx, other, run1.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("get run other user: %v", err)
	}

	// Mark quiet on a running run, with and without a reason.
	if err := st.MarkRoutineRunQuiet(ctx, u, run1.ID, "nothing new"); err != nil {
		t.Fatalf("MarkRoutineRunQuiet: %v", err)
	}
	if got, _ := st.GetRoutineRun(ctx, u, run1.ID); !got.Quiet || got.Summary != "nothing new" || got.State != contracts.RunStateRunning {
		t.Fatalf("after quiet: %+v", got)
	}
	if err := st.MarkRoutineRunQuiet(ctx, u, run3.ID, ""); err != nil {
		t.Fatalf("quiet without reason: %v", err)
	}
	if got, _ := st.GetRoutineRun(ctx, u, run3.ID); !got.Quiet || got.Summary != "" {
		t.Fatalf("quiet without reason: %+v", got)
	}
	if err := st.MarkRoutineRunQuiet(ctx, u, "missing", "x"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("quiet missing: %v", err)
	}

	// Open runs (cross-user): run1 and run3 are running; the skip is not.
	open, err := st.OpenRoutineRuns(ctx, 1<<60, 10_000)
	if err != nil {
		t.Fatalf("OpenRoutineRuns: %v", err)
	}
	var seen = map[string]bool{}
	for _, o := range open {
		if o.State != contracts.RunStateRunning {
			t.Fatalf("open run in state %q", o.State)
		}
		seen[o.ID] = true
	}
	if !seen[run1.ID] || !seen[run3.ID] || seen[skip.ID] {
		t.Fatalf("open runs: %v", seen)
	}
	// beforeMs is exclusive of newer runs.
	open, _ = st.OpenRoutineRuns(ctx, 1_500, 10_000)
	seen = map[string]bool{}
	for _, o := range open {
		seen[o.ID] = true
	}
	if !seen[run1.ID] || seen[run3.ID] {
		t.Fatalf("open runs before 1500: %v", seen)
	}

	// Finish: the winner posts, the summary is recorded and the run leaves the open list.
	ok, err := st.FinishRoutineRun(ctx, u, run1.ID, contracts.OutcomeQuiet, "done quietly", 4_000)
	if err != nil || !ok {
		t.Fatalf("FinishRoutineRun: %v %v", ok, err)
	}
	got, _ := st.GetRoutineRun(ctx, u, run1.ID)
	if got.State != contracts.RunStateDone || got.Outcome != contracts.OutcomeQuiet || got.Summary != "done quietly" || got.FinishedAt != 4_000 {
		t.Fatalf("finished run: %+v", got)
	}
	if ok, _ := st.FinishRoutineRun(ctx, u, run1.ID, contracts.OutcomePosted, "again", 5_000); ok {
		t.Fatal("second finish must lose")
	}
	if got, _ := st.GetRoutineRun(ctx, u, run1.ID); got.Outcome != contracts.OutcomeQuiet || got.FinishedAt != 4_000 {
		t.Fatalf("second finish changed the run: %+v", got)
	}
	// Mark quiet is a no-op (not an error) after done and leaves the summary alone.
	if err := st.MarkRoutineRunQuiet(ctx, u, run1.ID, "late"); err != nil {
		t.Fatalf("quiet after done: %v", err)
	}
	if got, _ := st.GetRoutineRun(ctx, u, run1.ID); got.Summary != "done quietly" || got.Outcome != contracts.OutcomeQuiet {
		t.Fatalf("quiet after done changed the run: %+v", got)
	}
	if ok, _ := st.FinishRoutineRun(ctx, other, run3.ID, contracts.OutcomePosted, "x", 1); ok {
		t.Fatal("other user must not finish the run")
	}
	// Summary clip.
	if ok, _ := st.FinishRoutineRun(ctx, u, run3.ID, contracts.OutcomePosted, strings.Repeat("s", contracts.MaxRoutineRunSummary+100), 6_000); !ok {
		t.Fatal("finish run3")
	}
	if got, _ := st.GetRoutineRun(ctx, u, run3.ID); len(got.Summary) != contracts.MaxRoutineRunSummary {
		t.Fatalf("summary clip: %d", len(got.Summary))
	}

	// List: newest first, limit.
	runs, err := st.ListRoutineRuns(ctx, u, r.ID, 0)
	if err != nil || len(runs) != 3 || runs[0].ID != run3.ID || runs[1].ID != skip.ID || runs[2].ID != run1.ID {
		t.Fatalf("ListRoutineRuns: %v %v", ids(runs), err)
	}
	if runs, _ := st.ListRoutineRuns(ctx, u, r.ID, 2); len(runs) != 2 {
		t.Fatalf("limit 2 returned %d", len(runs))
	}
	if runs, _ := st.ListRoutineRuns(ctx, other, r.ID, 0); len(runs) != 0 {
		t.Fatalf("other user lists %d runs", len(runs))
	}
}

func ids(runs []contracts.RoutineRun) []string {
	out := make([]string, len(runs))
	for i, r := range runs {
		out[i] = r.ID
	}
	return out
}

func routineFinishRace(t *testing.T, st RoutinesStore, u string) {
	ctx := context.Background()
	r := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "finish-race"})
	run, err := st.CreateRoutineRun(ctx, contracts.RoutineRun{RoutineID: r.ID, UserID: u, BotID: "b"})
	if err != nil {
		t.Fatalf("CreateRoutineRun: %v", err)
	}
	const n = 16
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ok, err := st.FinishRoutineRun(ctx, u, run.ID, contracts.OutcomePosted, fmt.Sprintf("winner %d", i), int64(100+i))
			if err != nil {
				errs <- err
				return
			}
			if ok {
				wins.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("FinishRoutineRun: %v", err)
	}
	if wins.Load() != 1 {
		t.Fatalf("%d finish winners, want exactly 1", wins.Load())
	}
	// Later calls lose.
	if ok, err := st.FinishRoutineRun(ctx, u, run.ID, contracts.OutcomeFailed, "late", 999); ok || err != nil {
		t.Fatalf("late finish: %v %v", ok, err)
	}
	got, _ := st.GetRoutineRun(ctx, u, run.ID)
	if got.State != contracts.RunStateDone || got.Outcome != contracts.OutcomePosted || !strings.HasPrefix(got.Summary, "winner ") {
		t.Fatalf("final run: %+v", got)
	}
}

func mkTrigger(t *testing.T, st RoutinesStore, u, routineID, hash string) contracts.Trigger {
	t.Helper()
	tr, err := st.CreateTrigger(context.Background(), contracts.Trigger{
		UserID: u, RoutineID: routineID, Name: "gh push", TokenHash: hash, TokenHint: "wxyz", Secret: "s3cret", Enabled: true})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	return tr
}

func routineTriggers(t *testing.T, st RoutinesStore, u, other string) {
	ctx := context.Background()
	salt := fmt.Sprintf("%d", time.Now().UnixNano())
	r := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "hooked"})
	r2 := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "hooked2"})

	tr := mkTrigger(t, st, u, r.ID, "hash-a-"+salt)
	if tr.ID == "" || tr.Kind != contracts.TriggerWebhook || tr.PerHour != contracts.DefaultTriggerPerHour || tr.CreatedAt == 0 {
		t.Fatalf("trigger defaults: %+v", tr)
	}
	got, err := st.GetTrigger(ctx, u, tr.ID)
	if err != nil || got.Secret != "s3cret" || got.TokenHint != "wxyz" || !got.Enabled || got.RoutineID != r.ID {
		t.Fatalf("GetTrigger: %+v %v", got, err)
	}
	if _, err := st.GetTrigger(ctx, other, tr.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("other user get trigger: %v", err)
	}
	// Disabled flag survives creation.
	dis, err := st.CreateTrigger(ctx, contracts.Trigger{UserID: u, RoutineID: r2.ID, TokenHash: "hash-b-" + salt, PerHour: 5000})
	if err != nil || dis.Enabled || dis.PerHour != contracts.MaxTriggerPerHour {
		t.Fatalf("disabled trigger: %+v %v", dis, err)
	}

	// Unique token hash across users.
	if _, err := st.CreateTrigger(ctx, contracts.Trigger{UserID: other, RoutineID: "x", TokenHash: "hash-a-" + salt}); err == nil {
		t.Fatal("duplicate token hash must fail")
	}
	if _, err := st.CreateTrigger(ctx, contracts.Trigger{UserID: u, RoutineID: r.ID, TokenHash: "hash-a-" + salt}); err == nil ||
		!errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("duplicate token hash in one account: %v", err)
	}

	// TriggerByTokenHash is cross-user.
	byHash, err := st.TriggerByTokenHash(ctx, "hash-a-"+salt)
	if err != nil || byHash.ID != tr.ID || byHash.UserID != u {
		t.Fatalf("TriggerByTokenHash: %+v %v", byHash, err)
	}
	if _, err := st.TriggerByTokenHash(ctx, "nope-"+salt); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("unknown hash: %v", err)
	}
	if _, err := st.TriggerByTokenHash(ctx, ""); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("empty hash: %v", err)
	}

	// List by routine and by user.
	if l, _ := st.ListTriggers(ctx, u, r.ID); len(l) != 1 || l[0].ID != tr.ID {
		t.Fatalf("ListTriggers routine: %+v", l)
	}
	if l, _ := st.ListTriggers(ctx, u, ""); len(l) != 2 || l[0].ID != tr.ID {
		t.Fatalf("ListTriggers user: %+v", l)
	}
	if l, _ := st.ListTriggers(ctx, other, ""); len(l) != 0 {
		t.Fatalf("other user lists %d triggers", len(l))
	}

	// Patch.
	up, err := st.UpdateTrigger(ctx, u, tr.ID, contracts.TriggerPatch{
		Name: ptr("renamed"), Secret: ptr(""), Enabled: ptr(false), PerHour: ptr(7), LastFiredAt: ptr(int64(4242))})
	if err != nil || up.Name != "renamed" || up.Secret != "" || up.Enabled || up.PerHour != 7 || up.LastFiredAt != 4242 ||
		up.TokenHash != tr.TokenHash {
		t.Fatalf("UpdateTrigger: %+v %v", up, err)
	}
	if _, err := st.UpdateTrigger(ctx, other, tr.ID, contracts.TriggerPatch{Name: ptr("x")}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("other user update trigger: %v", err)
	}

	// Delete.
	if err := st.DeleteTrigger(ctx, other, tr.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("other user delete trigger: %v", err)
	}
	if err := st.DeleteTrigger(ctx, u, tr.ID); err != nil {
		t.Fatalf("DeleteTrigger: %v", err)
	}
	if _, err := st.TriggerByTokenHash(ctx, "hash-a-"+salt); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("hash after delete: %v", err)
	}
	if err := st.DeleteTrigger(ctx, u, tr.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second delete trigger: %v", err)
	}
}

func triggerDedupe(t *testing.T, st RoutinesStore, u string) {
	ctx := context.Background()
	salt := fmt.Sprintf("%d", time.Now().UnixNano())
	r := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "events"})
	tr := mkTrigger(t, st, u, r.ID, "ev-a-"+salt)
	tr2 := mkTrigger(t, st, u, r.ID, "ev-b-"+salt)

	rec := func(trig contracts.Trigger, key, status string, at int64) (contracts.TriggerEvent, bool) {
		t.Helper()
		e, ins, err := st.RecordTriggerEvent(ctx, contracts.TriggerEvent{
			TriggerID: trig.ID, UserID: u, DedupeKey: key, Status: status, ReceivedAt: at,
			Payload: `{"k":"` + key + `"}`})
		if err != nil {
			t.Fatalf("RecordTriggerEvent(%s,%s): %v", key, status, err)
		}
		return e, ins
	}
	e1, ins := rec(tr, "k1", contracts.TriggerAccepted, 1_000)
	if !ins || e1.ID == "" {
		t.Fatalf("first accepted: %+v %v", e1, ins)
	}
	if _, ins := rec(tr, "k1", contracts.TriggerAccepted, 2_000); ins {
		t.Fatal("same key accepted twice")
	}
	// Same key on another trigger is independent.
	if _, ins := rec(tr2, "k1", contracts.TriggerAccepted, 2_500); !ins {
		t.Fatal("same key on another trigger must be accepted")
	}
	// Non-accepted statuses are always stored, even with the same key (the
	// duplicate itself, rate limits, bad signatures, disabled).
	for i, st := range []string{contracts.TriggerDuplicate, contracts.TriggerDuplicate, contracts.TriggerRateLimited,
		contracts.TriggerBadSignature, contracts.TriggerDisabled} {
		if _, ins := rec(tr, "k1", st, int64(3_000+i)); !ins {
			t.Fatalf("status %q must always be stored", st)
		}
	}
	// A rejected delivery does not block a later accepted one with another key,
	// and does not count as accepted for the same key.
	if _, ins := rec(tr, "k2", contracts.TriggerRateLimited, 4_000); !ins {
		t.Fatal("rate limited stored")
	}
	if _, ins := rec(tr, "k2", contracts.TriggerAccepted, 4_100); !ins {
		t.Fatal("accepted after a non-accepted with the same key must be stored")
	}

	// Count only counts accepted events in the window.
	n, err := st.CountTriggerEvents(ctx, tr.ID, 0)
	if err != nil || n != 2 {
		t.Fatalf("count all: %d %v", n, err)
	}
	if n, _ := st.CountTriggerEvents(ctx, tr.ID, 1_001); n != 1 {
		t.Fatalf("count since 1001: %d", n)
	}
	if n, _ := st.CountTriggerEvents(ctx, tr.ID, 4_100); n != 1 {
		t.Fatalf("count since 4100 (inclusive): %d", n)
	}
	if n, _ := st.CountTriggerEvents(ctx, tr.ID, 4_101); n != 0 {
		t.Fatalf("count since 4101: %d", n)
	}

	// Payload round trip and clipping, SetTriggerEventRun, GetTriggerEvent.
	big, ins, err := st.RecordTriggerEvent(ctx, contracts.TriggerEvent{
		TriggerID: tr2.ID, UserID: u, DedupeKey: "big", Status: contracts.TriggerAccepted,
		Payload: strings.Repeat("p", contracts.MaxTriggerPayload+500)})
	if err != nil || !ins {
		t.Fatalf("big payload: %v %v", ins, err)
	}
	if err := st.SetTriggerEventRun(ctx, u, big.ID, "run-77"); err != nil {
		t.Fatalf("SetTriggerEventRun: %v", err)
	}
	gotEv, err := st.GetTriggerEvent(ctx, u, big.ID)
	if err != nil || gotEv.RunID != "run-77" || len(gotEv.Payload) != contracts.MaxTriggerPayload || gotEv.Status != contracts.TriggerAccepted ||
		gotEv.ReceivedAt == 0 {
		t.Fatalf("GetTriggerEvent: %+v %v", gotEv, err)
	}
	if _, err := st.GetTriggerEvent(ctx, "other-"+salt, big.ID); err == nil {
		t.Fatal("event readable by another user")
	}
	if err := st.SetTriggerEventRun(ctx, u, "missing", "r"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("set run missing: %v", err)
	}

	// List: newest first, limit.
	evs, err := st.ListTriggerEvents(ctx, u, tr.ID, 0)
	if err != nil || len(evs) != 8 {
		t.Fatalf("ListTriggerEvents: %d %v", len(evs), err)
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].ReceivedAt > evs[i-1].ReceivedAt {
			t.Fatalf("events not newest first: %+v", evs)
		}
	}
	if evs, _ := st.ListTriggerEvents(ctx, u, tr.ID, 3); len(evs) != 3 {
		t.Fatalf("limit 3 returned %d", len(evs))
	}
}

func triggerDedupeRace(t *testing.T, st RoutinesStore, u string) {
	ctx := context.Background()
	salt := fmt.Sprintf("%d", time.Now().UnixNano())
	r := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "dedupe-race"})
	tr := mkTrigger(t, st, u, r.ID, "race-"+salt)
	const n = 16
	var inserted atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, ins, err := st.RecordTriggerEvent(ctx, contracts.TriggerEvent{
				TriggerID: tr.ID, UserID: u, DedupeKey: "same-delivery", Status: contracts.TriggerAccepted, Payload: "{}"})
			if err != nil {
				errs <- err
				return
			}
			if ins {
				inserted.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("RecordTriggerEvent: %v", err)
	}
	if inserted.Load() != 1 {
		t.Fatalf("%d inserted, want exactly 1", inserted.Load())
	}
	evs, _ := st.ListTriggerEvents(ctx, u, tr.ID, 0)
	if len(evs) != 1 {
		t.Fatalf("%d events stored, want 1", len(evs))
	}
	if c, _ := st.CountTriggerEvents(ctx, tr.ID, 0); c != 1 {
		t.Fatalf("count %d, want 1", c)
	}
}

func routineCascade(t *testing.T, st RoutinesStore, u string) {
	ctx := context.Background()
	salt := fmt.Sprintf("%d", time.Now().UnixNano())
	r := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "doomed"})
	keep := mustRoutine(t, st, contracts.Routine{UserID: u, BotID: "b", Name: "keeper"})
	run, _ := st.CreateRoutineRun(ctx, contracts.RoutineRun{RoutineID: r.ID, UserID: u, BotID: "b", TaskID: "doomed-task"})
	keepRun, _ := st.CreateRoutineRun(ctx, contracts.RoutineRun{RoutineID: keep.ID, UserID: u, BotID: "b", TaskID: "keeper-task"})
	tr := mkTrigger(t, st, u, r.ID, "casc-"+salt)
	keepTr := mkTrigger(t, st, u, keep.ID, "casc-keep-"+salt)
	ev, _, err := st.RecordTriggerEvent(ctx, contracts.TriggerEvent{TriggerID: tr.ID, UserID: u, DedupeKey: "d", Status: contracts.TriggerAccepted})
	if err != nil {
		t.Fatalf("RecordTriggerEvent: %v", err)
	}
	keepEv, _, _ := st.RecordTriggerEvent(ctx, contracts.TriggerEvent{TriggerID: keepTr.ID, UserID: u, DedupeKey: "d", Status: contracts.TriggerAccepted})

	if err := st.DeleteRoutine(ctx, u, r.ID); err != nil {
		t.Fatalf("DeleteRoutine: %v", err)
	}
	if _, err := st.GetRoutineRun(ctx, u, run.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("run survived: %v", err)
	}
	if _, err := st.RoutineRunByTask(ctx, u, "doomed-task"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("run by task survived: %v", err)
	}
	if _, err := st.GetTrigger(ctx, u, tr.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("trigger survived: %v", err)
	}
	if _, err := st.TriggerByTokenHash(ctx, "casc-"+salt); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("trigger by hash survived: %v", err)
	}
	if _, err := st.GetTriggerEvent(ctx, u, ev.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("event survived: %v", err)
	}
	if n, _ := st.CountTriggerEvents(ctx, tr.ID, 0); n != 0 {
		t.Fatalf("events counted after delete: %d", n)
	}
	// The other routine is untouched.
	if _, err := st.GetRoutineRun(ctx, u, keepRun.ID); err != nil {
		t.Fatalf("keeper run: %v", err)
	}
	if _, err := st.GetTrigger(ctx, u, keepTr.ID); err != nil {
		t.Fatalf("keeper trigger: %v", err)
	}
	if _, err := st.GetTriggerEvent(ctx, u, keepEv.ID); err != nil {
		t.Fatalf("keeper event: %v", err)
	}
	// Deleting a trigger removes its events too.
	if err := st.DeleteTrigger(ctx, u, keepTr.ID); err != nil {
		t.Fatalf("DeleteTrigger: %v", err)
	}
	if _, err := st.GetTriggerEvent(ctx, u, keepEv.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("event survived trigger delete: %v", err)
	}
}

func botUsage(t *testing.T, st RoutinesStore, u, other string) {
	ctx := context.Background()
	// Legacy counter first: bot '' row.
	if n, err := st.IncrLLMUsage(ctx, u, "2026-01-01", 3); err != nil || n != 3 {
		t.Fatalf("IncrLLMUsage: %d %v", n, err)
	}
	// A bot row adds to the day total across bots.
	n, err := st.AddBotLLMUsage(ctx, u, "botA", "2026-01-01", 2, 100, 40)
	if err != nil || n != 5 {
		t.Fatalf("AddBotLLMUsage botA: %d %v", n, err)
	}
	if n, _ = st.AddBotLLMUsage(ctx, u, "botB", "2026-01-01", 4, 7, 8); n != 9 {
		t.Fatalf("total after botB: %d", n)
	}
	if n, _ = st.AddBotLLMUsage(ctx, u, "botA", "2026-01-01", 1, 50, 10); n != 10 {
		t.Fatalf("total after second botA: %d", n)
	}
	// IncrLLMUsage returns the user's total across bots.
	if n, err = st.IncrLLMUsage(ctx, u, "2026-01-01", 1); err != nil || n != 11 {
		t.Fatalf("IncrLLMUsage total: %d %v", n, err)
	}
	// Another day and another user are separate.
	if n, _ = st.AddBotLLMUsage(ctx, u, "botA", "2026-01-02", 6, 600, 60); n != 6 {
		t.Fatalf("next day total: %d", n)
	}
	if n, _ = st.AddBotLLMUsage(ctx, other, "botA", "2026-01-01", 1, 1, 1); n != 1 {
		t.Fatalf("other user total: %d", n)
	}
	// Zero-request add (tokens only) still returns the total.
	if n, _ = st.AddBotLLMUsage(ctx, u, "botA", "2026-01-02", 0, 5, 5); n != 6 {
		t.Fatalf("tokens-only add total: %d", n)
	}

	rows, err := st.BotUsage(ctx, u, "botA", "2026-01-01", "2026-01-31")
	if err != nil || len(rows) != 2 {
		t.Fatalf("BotUsage botA: %+v %v", rows, err)
	}
	if rows[0] != (contracts.BotUsageDay{Day: "2026-01-01", Requests: 3, TokensIn: 150, TokensOut: 50}) ||
		rows[1] != (contracts.BotUsageDay{Day: "2026-01-02", Requests: 6, TokensIn: 605, TokensOut: 65}) {
		t.Fatalf("BotUsage botA rows: %+v", rows)
	}
	if rows, _ := st.BotUsage(ctx, u, "botA", "2026-01-02", "2026-01-02"); len(rows) != 1 || rows[0].Day != "2026-01-02" {
		t.Fatalf("BotUsage window: %+v", rows)
	}
	if rows, _ := st.BotUsage(ctx, u, "botB", "2026-01-01", "2026-01-31"); len(rows) != 1 || rows[0].Requests != 4 {
		t.Fatalf("BotUsage botB: %+v", rows)
	}
	if rows, _ := st.BotUsage(ctx, u, "", "2026-01-01", "2026-01-31"); len(rows) != 1 || rows[0].Requests != 4 {
		t.Fatalf("BotUsage unattributed: %+v", rows)
	}
	if rows, _ := st.BotUsage(ctx, u, "nobody", "2026-01-01", "2026-01-31"); len(rows) != 0 {
		t.Fatalf("BotUsage unknown bot: %+v", rows)
	}

	// Concurrent adds on the same row do not lose updates.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := st.AddBotLLMUsage(ctx, other, "botC", "2026-02-01", 1, 10, 1); err != nil {
				t.Errorf("concurrent add: %v", err)
			}
		}()
	}
	wg.Wait()
	if rows, _ := st.BotUsage(ctx, other, "botC", "2026-02-01", "2026-02-01"); len(rows) != 1 ||
		rows[0].Requests != 8 || rows[0].TokensIn != 80 || rows[0].TokensOut != 8 {
		t.Fatalf("concurrent adds: %+v", rows)
	}
}

func messageMeta(t *testing.T, st RoutinesStore, u string) {
	ctx := context.Background()
	th, err := st.CreateThread(ctx, u, contracts.Thread{Title: "dm"})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	meta := `{"type":"routine_created","routine_id":"r1","routine_name":"Brief","enabled":false}`
	if err := st.SaveMessage(ctx, u, contracts.Message{
		ID: "meta-1", ThreadID: th.ID, Role: "system", Content: "Created routine Brief",
		AuthorKind: contracts.AuthorSystem, Meta: meta,
		CreatedAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatalf("SaveMessage meta: %v", err)
	}
	if err := st.SaveMessage(ctx, u, contracts.Message{ID: "plain-1", ThreadID: th.ID, Role: "user", Content: "hi"}); err != nil {
		t.Fatalf("SaveMessage plain: %v", err)
	}
	if err := st.SaveMessage(ctx, u, contracts.Message{
		ID: "long-1", ThreadID: th.ID, Role: "system", Content: "long",
		Meta: strings.Repeat("m", contracts.MaxMessageMeta+200)}); err != nil {
		t.Fatalf("SaveMessage long meta: %v", err)
	}
	msgs, err := st.ListMessages(ctx, u, th.ID)
	if err != nil || len(msgs) != 3 {
		t.Fatalf("ListMessages: %d %v", len(msgs), err)
	}
	byID := map[string]contracts.Message{}
	for _, m := range msgs {
		byID[m.ID] = m
	}
	if byID["meta-1"].Meta != meta || byID["meta-1"].Role != "system" || byID["meta-1"].AuthorKind != contracts.AuthorSystem {
		t.Fatalf("meta round trip: %+v", byID["meta-1"])
	}
	if byID["plain-1"].Meta != "" {
		t.Fatalf("plain message meta: %q", byID["plain-1"].Meta)
	}
	if len(byID["long-1"].Meta) != contracts.MaxMessageMeta {
		t.Fatalf("meta clip: %d", len(byID["long-1"].Meta))
	}
	// Rewriting a message in place keeps its meta.
	if err := st.SaveMessage(ctx, u, contracts.Message{
		ID: "meta-1", ThreadID: th.ID, Role: "system", Content: "Created routine Brief (edited)"}); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	msgs, _ = st.ListMessages(ctx, u, th.ID)
	for _, m := range msgs {
		if m.ID == "meta-1" && (m.Meta != meta || !strings.HasSuffix(m.Content, "(edited)")) {
			t.Fatalf("rewrite lost meta or content: %+v", m)
		}
	}
}
