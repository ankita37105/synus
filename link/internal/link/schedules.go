package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/hermes"
)

// ---- schedules (agent cron jobs) ----

// agentJobID is the agent's job id syntax (gateway/platforms/api_server.py _JOB_ID_RE).
var agentJobID = regexp.MustCompile(`^[a-f0-9]{12}$`)

const maxSchedules = 200

func (h *Handler) handleScheduleSet(f Frame) {
	var d ScheduleSetData
	if err := json.Unmarshal(f.Data, &d); err != nil || !agentJobID.MatchString(d.ScheduleID) {
		h.ack(f, errors.New("invalid schedule_set payload"), nil)
		return
	}
	if h.Agent == nil {
		h.ack(f, errors.New("no agent on this node"), nil)
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 20*time.Second)
	err := h.Agent.SetJobEnabled(ctx, d.ScheduleID, d.Enabled)
	cancel()
	extra := map[string]any{"schedule_id": d.ScheduleID, "enabled": d.Enabled}
	if err != nil {
		h.Log.Warn("schedule_set failed", "schedule_id", d.ScheduleID, "enabled", d.Enabled, "error", err)
		var ae *hermes.APIError
		if errors.As(err, &ae) && ae.Status == 404 {
			h.ack(f, errors.New("no such schedule on this node"), extra)
		} else {
			h.ack(f, errors.New("could not update the schedule on the agent"), extra)
		}
		return
	}
	h.Log.Info("schedule updated", "schedule_id", d.ScheduleID, "enabled", d.Enabled)
	h.ack(f, nil, extra)
	h.ReportSchedules(true)
}

// ReportSchedules sends `schedules` when the list changed since the last send on this
// connection (or always with force), then forwards new cron runs and queued cron approvals
// to the Scheduled thread. Errors (agent down, cron unavailable) are silent.
func (h *Handler) ReportSchedules(force bool) {
	if h.Agent == nil || h.session() == nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	raw, err := h.listCronJobs(ctx)
	cancel()
	if err != nil {
		h.Log.Debug("listing agent schedules failed", "error", err)
		return
	}
	jobs := make([]hermes.Job, len(raw))
	for i := range raw {
		jobs[i] = raw[i].Job
	}
	list := SchedulesFromJobs(jobs)
	b, _ := json.Marshal(list)
	sum := sha256.Sum256(b)
	h.mu.Lock()
	same := h.schedSent && sum == h.schedHash
	h.mu.Unlock()
	if !same || force {
		if h.send(TypeSchedules, map[string]any{"schedules": list}) {
			h.mu.Lock()
			h.schedHash, h.schedSent = sum, true
			h.mu.Unlock()
		}
	}
	h.pollCron(raw)
}

// Schedule is one entry of the `schedules` frame.
type Schedule struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Cron       string `json:"cron"`
	Enabled    bool   `json:"enabled"`
	NextRun    *int64 `json:"next_run"`
	LastStatus string `json:"last_status"`
}

// SchedulesFromJobs maps agent cron jobs to contract schedules.
func SchedulesFromJobs(jobs []hermes.Job) []Schedule {
	out := make([]Schedule, 0, len(jobs))
	for _, j := range jobs {
		if !agentJobID.MatchString(j.ID) {
			continue
		}
		s := Schedule{ID: j.ID, Name: cleanText(j.Name, 200), Enabled: j.Enabled == nil || *j.Enabled}
		if j.State == "paused" {
			s.Enabled = false
		}
		if e, ok := j.Schedule["expr"].(string); ok && e != "" {
			s.Cron = e
		} else if j.ScheduleDisplay != "" {
			s.Cron = j.ScheduleDisplay
		} else if d, ok := j.Schedule["display"].(string); ok {
			s.Cron = d
		}
		s.Cron = cleanText(s.Cron, 100)
		if j.LastStatus != nil {
			s.LastStatus = cleanText(*j.LastStatus, 200)
		}
		s.NextRun = parseNextRun(j.NextRunAt)
		out = append(out, s)
		if len(out) == maxSchedules {
			break
		}
	}
	return out
}

func parseNextRun(v any) *int64 {
	var t time.Time
	switch x := v.(type) {
	case float64:
		if x <= 0 {
			return nil
		}
		n := int64(x)
		return &n
	case string:
		var err error
		if t, err = time.Parse(time.RFC3339Nano, x); err != nil {
			if t, err = time.Parse("2006-01-02T15:04:05.999999999", x); err != nil {
				return nil
			}
		}
	default:
		return nil
	}
	n := t.Unix()
	return &n
}

// ---- cron runs and approvals reported to chat (v3.3) ----
//
// The agent's scheduler writes `synus_run` ({seq, at, ok, status, error?, output}) onto a job after each
// run and lists the dangerous commands a job is waiting on in `synus_pending_approvals` (agent/cron/
// synus_bridge.py). Every minute (ReportSchedules) and, while approvals wait, every few seconds, the link
// reads GET /api/jobs and
//
//   - announces each new run with schedule_run, waits for schedule_run_ack and then reports the output as
//     a message plus task_update frames on the task the hub made in the server's "Scheduled" thread;
//   - gives every pending approval its own task there (approval_request with source "schedule"). The
//     answer (respond frame) goes back to the agent as a signed POST /api/jobs/{id}/run.
//
// The hub makes tasks idempotently from request_id, so a link restart that announces a run twice is safe.

const (
	// cronBackfill is how old a run may be and still be reported by a link that has just started.
	cronBackfill     = 2 * time.Hour
	cronAckWait      = 30 * time.Second
	cronWatchEvery   = 3 * time.Second
	maxCronCommand   = 2000
	maxCronMessage   = 14000
	maxCronCards     = 20
	cronDecisionOnce = "once"
	cronDecisionDeny = "deny"
)

// scheduleCaps lists the capabilities built in this file (CapScheduleRuns).
func scheduleCaps() []string { return []string{CapScheduleRuns} }

type synusRun struct {
	Seq    int    `json:"seq"`
	At     string `json:"at"`
	OK     bool   `json:"ok"`
	Status string `json:"status"`
	Manual bool   `json:"manual"`
	Error  string `json:"error"`
	Output string `json:"output"`
	// OriginThread is the Synus thread that created the job (cron/synus_bridge.py), "" when none.
	OriginThread string `json:"origin_thread"`
}

// originThreadRe matches a thread id the agent may report as a job's origin (same as synus_bridge.py).
var originThreadRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// cleanOriginThread keeps a well-formed origin thread id, else "".
func cleanOriginThread(s string) string {
	if s = strings.TrimSpace(s); originThreadRe.MatchString(s) {
		return s
	}
	return ""
}

type pendingApproval struct {
	ID          string `json:"id"`
	Command     string `json:"command"`
	Description string `json:"description"`
	ExpiresAt   string `json:"expires_at"`
}

// rawJob is an agent job with the fields the Synus overlay adds.
type rawJob struct {
	hermes.Job
	SynusRun *synusRun         `json:"synus_run"`
	Pending  []pendingApproval `json:"synus_pending_approvals"`
	// OriginThread is the job field synus_origin_thread (the thread that created the job).
	OriginThread string `json:"synus_origin_thread"`
}

var cronHTTP = &http.Client{Timeout: 20 * time.Second}

// listCronJobs is GET /api/jobs?include_disabled=true with the Synus fields kept.
func (h *Handler) listCronJobs(ctx context.Context) ([]rawJob, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(h.Agent.BaseURL, "/")+"/api/jobs?include_disabled=true", nil)
	if err != nil {
		return nil, err
	}
	if k := h.Agent.Key(); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := cronHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &hermes.APIError{Status: resp.StatusCode, Message: "listing jobs failed"}
	}
	var out struct {
		Jobs []rawJob `json:"jobs"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out.Jobs, nil
}

type cronCard struct {
	jobID, aid, approvalID string
	command                string
	taskID, threadID       string
	decision               string // set by the user's answer
}

type cronState struct {
	mu       sync.Mutex
	seen     map[string]int // job id -> last run seq forwarded (or skipped as too old)
	inflight map[string]bool
	acks     map[string]chan ScheduleRunAckData
	cards    map[string]*cronCard // by approval id (what the hub echoes in respond)
	opening  map[string]bool      // approvals being announced
	watching bool
}

var cronStates sync.Map // *Handler -> *cronState

func (h *Handler) cron() *cronState {
	if v, ok := cronStates.Load(h); ok {
		return v.(*cronState)
	}
	v, _ := cronStates.LoadOrStore(h, &cronState{
		seen: map[string]int{}, inflight: map[string]bool{}, acks: map[string]chan ScheduleRunAckData{},
		cards: map[string]*cronCard{}, opening: map[string]bool{},
	})
	return v.(*cronState)
}

// pollCron forwards new runs and approvals found in one job listing.
func (h *Handler) pollCron(jobs []rawJob) {
	st := h.cron()
	pendingNow := map[string]bool{}
	live := map[string]bool{}
	for i := range jobs {
		j := jobs[i]
		if !agentJobID.MatchString(j.ID) {
			continue
		}
		live[j.ID] = true
		if r := j.SynusRun; r != nil && r.Seq > 0 {
			st.mu.Lock()
			last, known := st.seen[j.ID]
			key := j.ID + "#" + strconv.Itoa(r.Seq)
			fresh := r.Seq > last && !st.inflight[key]
			if fresh && !known && cronTooOld(r.At) {
				st.seen[j.ID] = r.Seq // a run from before this link started: not news
				fresh = false
			}
			if fresh {
				st.inflight[key] = true
			}
			st.mu.Unlock()
			if fresh {
				go h.forwardCronRun(j, *r, key)
			}
		}
		for _, p := range j.Pending {
			if p.ID == "" || len(p.ID) > 32 {
				continue
			}
			aid := cronApprovalID(j.ID, p.ID)
			pendingNow[aid] = true
			st.mu.Lock()
			_, have := st.cards[aid]
			busy := st.opening[aid] || len(st.cards) >= maxCronCards
			if !have && !busy {
				st.opening[aid] = true
			}
			st.mu.Unlock()
			if !have && !busy {
				go h.announceCronApproval(j, p, aid)
			}
		}
	}
	// A card whose approval left the job was answered, expired or its job was deleted.
	st.mu.Lock()
	var done []*cronCard
	for aid, c := range st.cards {
		if !pendingNow[aid] || !live[c.jobID] {
			done = append(done, c)
			delete(st.cards, aid)
		}
	}
	waiting := len(st.cards) > 0 || len(pendingNow) > 0
	st.mu.Unlock()
	for _, c := range done {
		go h.closeCronCard(c)
	}
	if waiting {
		h.watchCron()
	}
}

// watchCron polls fast while a cron approval waits (the minute tick would make the card slow).
func (h *Handler) watchCron() {
	st := h.cron()
	st.mu.Lock()
	if st.watching {
		st.mu.Unlock()
		return
	}
	st.watching = true
	st.mu.Unlock()
	go func() {
		defer func() { st.mu.Lock(); st.watching = false; st.mu.Unlock() }()
		for h.session() != nil {
			select {
			case <-h.base().Done():
				return
			case <-time.After(cronWatchEvery):
			}
			ctx, cancel := context.WithTimeout(h.base(), 10*time.Second)
			jobs, err := h.listCronJobs(ctx)
			cancel()
			if err != nil {
				continue
			}
			h.pollCron(jobs) // watching is set, so it does not start another watcher
			st.mu.Lock()
			idle := len(st.cards) == 0 && len(st.opening) == 0
			st.mu.Unlock()
			for _, j := range jobs {
				if len(j.Pending) > 0 {
					idle = false
				}
			}
			if idle {
				return
			}
		}
	}()
}

func cronTooOld(at string) bool {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return false
	}
	return time.Since(t) > cronBackfill
}

func cronApprovalID(jobID, id string) string { return jobID + "-" + cleanID(id) }

func cleanID(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s) && len(b) < 32; i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			b = append(b, c)
		}
	}
	return string(b)
}

type cronRefused struct{ code string }

func (e *cronRefused) Error() string { return "the hub refused the scheduled run (" + e.code + ")" }

// announceCronRun sends schedule_run and waits for the hub's task. A hub that does not know the frame
// (not_implemented) or refuses it yields a *cronRefused; any other error is worth a retry.
// originThread (may be "") asks the hub to put the task in the thread that created the job.
func (h *Handler) announceCronRun(requestID, jobID, name, originThread string, startedAt int64) (*taskState, error) {
	sess := h.session()
	if sess == nil {
		return nil, errors.New("not connected")
	}
	st := h.cron()
	id := NewID()
	ch := make(chan ScheduleRunAckData, 1)
	st.mu.Lock()
	st.acks[id] = ch
	st.mu.Unlock()
	defer func() { st.mu.Lock(); delete(st.acks, id); st.mu.Unlock() }()
	err := sess.SendFrame(Frame{ID: id, Type: TypeScheduleRun}, ScheduleRunData{
		RequestID: requestID, ScheduleID: jobID, Name: cleanText(name, 120), StartedAt: startedAt,
		OriginThread: cleanOriginThread(originThread),
	})
	if err != nil {
		return nil, err
	}
	select {
	case a := <-ch:
		if !a.OK || a.TaskID == "" {
			return nil, &cronRefused{code: a.Code}
		}
		return &taskState{taskID: a.TaskID, threadID: a.ThreadID, mode: "fast", approvals: map[string]pendingControl{}}, nil
	case <-time.After(cronAckWait):
		return nil, errors.New("the hub did not answer schedule_run")
	case <-h.base().Done():
		return nil, h.base().Err()
	}
}

// handleScheduleRunAck receives the hub's answer to a schedule_run frame.
func (h *Handler) handleScheduleRunAck(f Frame) {
	var d ScheduleRunAckData
	if err := json.Unmarshal(f.Data, &d); err != nil {
		return
	}
	st := h.cron()
	st.mu.Lock()
	ch := st.acks[d.RefID]
	st.mu.Unlock()
	if ch != nil {
		select {
		case ch <- d:
		default:
		}
	}
}

func cronRequestID(jobID string, r synusRun) string {
	sum := sha256.Sum256([]byte(r.At))
	return jobID + "-" + strconv.Itoa(r.Seq) + "-" + hex.EncodeToString(sum[:4])
}

func (h *Handler) forwardCronRun(j rawJob, r synusRun, key string) {
	st := h.cron()
	reqID := cronRequestID(j.ID, r)
	started := int64(0)
	if t, err := time.Parse(time.RFC3339Nano, r.At); err == nil {
		started = t.Unix()
	}
	t, err := h.announceCronRun(reqID, j.ID, firstNonEmpty(j.Name, "Scheduled run"), firstNonEmpty(r.OriginThread, j.OriginThread), started)
	st.mu.Lock()
	delete(st.inflight, key)
	st.mu.Unlock()
	if err != nil {
		var refused *cronRefused
		if errors.As(err, &refused) {
			// An older hub (not_implemented) or a bad payload: retrying never helps.
			h.Log.Debug("scheduled run not reported", "schedule_id", j.ID, "error", err)
			st.mu.Lock()
			st.seen[j.ID] = r.Seq
			st.mu.Unlock()
			return
		}
		h.Log.Debug("scheduled run will be retried", "schedule_id", j.ID, "error", err)
		return // seen is not advanced: the next poll tries again (the hub dedupes by request_id)
	}
	st.mu.Lock()
	if r.Seq > st.seen[j.ID] {
		st.seen[j.ID] = r.Seq
	}
	st.mu.Unlock()

	h.sendOrQueue(TypeEvent, h.taskEvent(t, "running", ""))
	h.sendOrQueue(TypeEvent, event(t, KindMessage, map[string]any{
		"id": "cron-" + reqID, "thread_id": t.threadID, "role": "assistant", "content": cronMessage(r),
		"created_at": time.Now().UTC().Format(time.RFC3339),
	}))
	status, errMsg := "done", ""
	if !r.OK {
		status, errMsg = "failed", firstNonEmpty(cleanText(redact(r.Error), 300), "the scheduled job failed")
	}
	if sum := makeSummary(firstNonEmpty(r.Output, errMsg)); sum != "" {
		h.sendOrQueue(TypeEvent, event(t, KindTaskSummary, map[string]any{"summary": sum}))
	}
	h.sendOrQueue(TypeEvent, h.taskEvent(t, status, errMsg))
	h.Log.Info("scheduled run reported", "schedule_id", j.ID, "seq", r.Seq, "status", status)
}

// cronMessage is the chat text of one run.
func cronMessage(r synusRun) string {
	out := strings.TrimSpace(redact(r.Output))
	if len(out) > maxCronMessage {
		out = truncate(out, maxCronMessage) + "\n\n[output trimmed]"
	}
	switch {
	case r.OK && out != "":
		return out
	case r.OK:
		return "The scheduled job finished without any output."
	}
	msg := "The scheduled job failed"
	if e := cleanText(redact(r.Error), 300); e != "" {
		msg += ": " + e
	} else {
		msg += "."
	}
	if out != "" {
		msg += "\n\n" + out
	}
	return msg
}

func (h *Handler) announceCronApproval(j rawJob, p pendingApproval, aid string) {
	st := h.cron()
	defer func() { st.mu.Lock(); delete(st.opening, aid); st.mu.Unlock() }()
	t, err := h.announceCronRun(aid, j.ID, firstNonEmpty(j.Name, "Scheduled job")+" needs approval", j.OriginThread, time.Now().Unix())
	if err != nil {
		h.Log.Debug("cron approval not announced", "schedule_id", j.ID, "error", err)
		return // the next poll tries again
	}
	card := &cronCard{jobID: j.ID, aid: p.ID, approvalID: aid, command: p.Command, taskID: t.taskID, threadID: t.threadID}
	st.mu.Lock()
	st.cards[aid] = card
	st.mu.Unlock()
	summary := cleanText(redact(firstNonEmpty(p.Description, "A scheduled job needs your approval")), 300)
	ev := map[string]any{
		"approval_id": aid, "kind": ApprovalKindCommand, "source": "schedule",
		"summary": "Scheduled job \"" + cleanText(j.Name, 80) + "\": " + summary,
		"command": truncate(redact(p.Command), maxCronCommand),
		"choices": []string{ChoiceOnce, ChoiceDeny},
	}
	if e, err := time.Parse(time.RFC3339Nano, p.ExpiresAt); err == nil {
		ev["expires_at"] = e.Unix()
	}
	h.sendOrQueue(TypeEvent, h.taskEvent(t, "running", ""))
	h.sendOrQueue(TypeEvent, event(t, KindApproval, ev))
	h.sendOrQueue(TypeEvent, h.taskEvent(t, "waiting", ""))
}

// closeCronCard ends the approval's task once the agent no longer waits for it.
func (h *Handler) closeCronCard(c *cronCard) {
	removeCronDecision(c.aid)
	t := &taskState{taskID: c.taskID, threadID: c.threadID, mode: "fast", approvals: map[string]pendingControl{}}
	st := h.cron()
	st.mu.Lock()
	decision := c.decision
	st.mu.Unlock()
	var text string
	switch decision {
	case cronDecisionOnce:
		text = "Approved. The scheduled job went ahead with: " + codeSpan(redact(c.command))
	case cronDecisionDeny:
		text = "Denied. The scheduled job did not run: " + codeSpan(redact(c.command))
	default:
		text = "No answer in time, so the scheduled job was not allowed to run: " + codeSpan(redact(c.command))
	}
	h.sendOrQueue(TypeEvent, h.taskEvent(t, "running", ""))
	h.sendOrQueue(TypeEvent, event(t, KindMessage, map[string]any{
		"id": "cron-" + c.approvalID + "-end", "thread_id": t.threadID, "role": "assistant", "content": text,
		"created_at": time.Now().UTC().Format(time.RFC3339),
	}))
	h.sendOrQueue(TypeEvent, h.taskEvent(t, "done", ""))
}

func codeSpan(s string) string {
	s = strings.ReplaceAll(truncate(strings.TrimSpace(s), 300), "`", "'")
	return "`" + s + "`"
}

// handleScheduleRespond answers a respond frame for a cron approval card; it reports false when
// the approval is not a cron one, so the caller carries on with a chat run's approvals.
func (h *Handler) handleScheduleRespond(f Frame) bool {
	var d RespondData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.ApprovalID == "" {
		return false
	}
	st := h.cron()
	st.mu.Lock()
	c := st.cards[d.ApprovalID]
	st.mu.Unlock()
	if c == nil || c.taskID != d.TaskID {
		return false
	}
	var decision string
	switch d.Decision {
	case DecisionApprove:
		decision = cronDecisionOnce
	case DecisionDeny:
		decision = cronDecisionDeny
	default:
		h.ack(f, errors.New("decision must be approve or deny"), nil)
		return true
	}
	if err := writeCronDecision(c.aid, decision); err != nil {
		h.Log.Warn("cron approval answer failed", "schedule_id", c.jobID, "error", err)
		h.ack(f, errors.New("could not pass the answer to the agent"), nil)
		return true
	}
	st.mu.Lock()
	c.decision = decision
	st.mu.Unlock()
	h.ack(f, nil, nil)
	return true
}

// defaultCronDecisionsDir is where the installer creates the answer directory: owned by the link
// account, world-readable, so the agent user can read answers but never write one.
const defaultCronDecisionsDir = "/var/lib/synus-cron-decisions"

var cronApprovalIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func cronDecisionsDir() string {
	if d := strings.TrimSpace(os.Getenv("SYNUS_CRON_DECISIONS_DIR")); d != "" {
		return d
	}
	return defaultCronDecisionsDir
}

// writeCronDecision tells the agent the answer: <dir>/<approval id>.json, 0644, written atomically.
// The agent (agent/cron/synus_bridge.py) only reads this directory; it cannot write it.
func writeCronDecision(aid, decision string) error {
	if !cronApprovalIDRe.MatchString(aid) {
		return errors.New("bad approval id")
	}
	dir := cronDecisionsDir()
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return errors.New("decisions directory missing")
	}
	pruneCronDecisions(dir, 24*time.Hour)
	body, _ := json.Marshal(map[string]string{"decision": decision})
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(body)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o644)
	}
	if werr == nil {
		werr = os.Rename(name, filepath.Join(dir, aid+".json"))
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

func removeCronDecision(aid string) {
	if cronApprovalIDRe.MatchString(aid) {
		_ = os.Remove(filepath.Join(cronDecisionsDir(), aid+".json"))
	}
}

// pruneCronDecisions drops answers whose card never closed (a restart in between).
func pruneCronDecisions(dir string, maxAge time.Duration) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if info, err := e.Info(); err == nil && !e.IsDir() && time.Since(info.ModTime()) > maxAge {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
