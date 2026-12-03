package link

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/synus/link/internal/hermes"
)

// Run state that outlives a link restart: task -> agent run id and the last
// stream seq are persisted (runs.json beside rules.json in the link state dir), runs
// re-attach on startup (the agent keeps the run and replays events after lastSeq),
// and hello.active_tasks lists what is still running. The file also remembers which
// threads already have an agent session on this node, so later runs send only the new input.

// runCaps lists the run-related capabilities built here.
func runCaps() []string {
	return []string{CapReattach, CapSessions, CapClarify, CapApprovalChoices, CapBots, CapRoutines, CapChannels, CapGatewayBots, CapLiveOutput}
}

const (
	maxKnownThreads = 5000
	// seqSaveEvery throttles lastSeq writes for deltas; other events are saved at once.
	seqSaveEvery = 150 * time.Millisecond
)

type savedTask struct {
	TaskID   string `json:"task_id"`
	ThreadID string `json:"thread_id"`
	// SessionKey is the run's agent session key when it is not the thread id (channel runs:
	// thread~bot, cyclesession.go). "" = the thread id.
	SessionKey string `json:"session_key,omitempty"`
	RunID      string `json:"run_id"`
	LastSeq    int    `json:"last_seq"`
	Mode       string `json:"mode,omitempty"`
	Model      string `json:"model,omitempty"`
	MessageID  string `json:"message_id,omitempty"`
	StartedAt  int64  `json:"started_at"`
	WorkDir    string `json:"work_dir,omitempty"`   // project directory (helper uploads)
	ReportKey  string `json:"report_key,omitempty"` // mission cycle report key (mission.go)
	// RoutineKey is a routine run's synus-routine report key (routine.go).
	RoutineKey string `json:"routine_key,omitempty"`
	// Bypass: the run has Bypass permissions (kept so a re-attached run still answers its own
	// questions, clarifyauto.go).
	Bypass bool `json:"bypass,omitempty"`
	// Resume is set while the task is parked for an update (drain.go): it is continued on the same
	// session after the update, also when the link itself was replaced.
	Resume *resumeIntent `json:"resume,omitempty"`
}

// key is the agent session key of the task's run: SessionKey, else the thread id.
func (t *savedTask) key() string { return firstNonEmpty(t.SessionKey, t.ThreadID) }

type runStateFile struct {
	Tasks   map[string]*savedTask `json:"tasks"`
	Threads map[string]int64      `json:"threads"` // session key (thread id) -> unix seconds of the last run here
	// Sessions: session key (thread id) -> agent session id of its latest mission cycle (cyclesession.go).
	Sessions map[string]string `json:"sessions,omitempty"`
}

// runStore persists the run state. Handler has no field for it (handlers.go is not part of
// this unit), so it is found through runStores.
type runStore struct {
	mu       sync.Mutex
	path     string // "" = memory only
	data     runStateFile
	loaded   bool
	resumed  bool
	lastSave time.Time
	dirty    bool
	timer    bool // a trailing save is scheduled
}

var runStores sync.Map // *Handler -> *runStore

func (h *Handler) runs() *runStore {
	if v, ok := runStores.Load(h); ok {
		return v.(*runStore)
	}
	path := ""
	if h.RulesFile != "" {
		path = filepath.Join(filepath.Dir(h.RulesFile), "runs.json")
	}
	v, _ := runStores.LoadOrStore(h, &runStore{path: path})
	return v.(*runStore)
}

// load reads the file once (s.mu held). A missing or corrupt file is an empty state.
func (s *runStore) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	s.data = runStateFile{Tasks: map[string]*savedTask{}, Threads: map[string]int64{}, Sessions: map[string]string{}}
	if s.path == "" {
		return
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var d runStateFile
	if json.Unmarshal(b, &d) != nil {
		return
	}
	if d.Tasks != nil {
		s.data.Tasks = d.Tasks
	}
	if d.Threads != nil {
		s.data.Threads = d.Threads
	}
	if d.Sessions != nil {
		s.data.Sessions = d.Sessions
	}
}

// save writes the file atomically (s.mu held).
func (s *runStore) save() {
	s.dirty = false
	s.lastSave = time.Now()
	if s.path == "" {
		return
	}
	if len(s.data.Threads) > maxKnownThreads {
		type kv struct {
			k string
			v int64
		}
		all := make([]kv, 0, len(s.data.Threads))
		for k, v := range s.data.Threads {
			all = append(all, kv{k, v})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].v > all[j].v })
		s.data.Threads = map[string]int64{}
		for _, e := range all[:maxKnownThreads] {
			s.data.Threads[e.k] = e.v
		}
		for k := range s.data.Sessions {
			if _, ok := s.data.Threads[k]; !ok {
				delete(s.data.Sessions, k)
			}
		}
	}
	b, err := json.Marshal(s.data)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.path), 0o700)
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil && os.Rename(tmp, s.path) == nil {
		return
	}
	// A failed write (e.g. the file is briefly held open on Windows) is retried shortly.
	_ = os.Remove(tmp)
	s.dirty = true
	s.armTimer()
}

// armTimer schedules a trailing save (s.mu held).
func (s *runStore) armTimer() {
	if s.timer {
		return
	}
	s.timer = true
	time.AfterFunc(seqSaveEvery, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.timer = false
		if s.dirty {
			s.save()
		}
	})
}

// hasThread reports whether the agent already has a session for the session key (the thread id,
// or thread~bot in a channel) on this node.
func (s *runStore) hasThread(id string) bool {
	if id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	_, ok := s.data.Threads[id]
	return ok
}

func (s *runStore) putTask(t *savedTask) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	s.data.Tasks[t.TaskID] = t
	if k := t.key(); k != "" {
		s.data.Threads[k] = time.Now().Unix()
	}
	s.save()
}

// seq records the last stream seq; force writes now, otherwise at most every seqSaveEvery.
func (s *runStore) seq(taskID string, seq int, force bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	t := s.data.Tasks[taskID]
	if t == nil || seq <= t.LastSeq {
		return
	}
	t.LastSeq = seq
	s.dirty = true
	if force || time.Since(s.lastSave) >= seqSaveEvery {
		s.save()
		return
	}
	// Throttled: make sure the newest seq still reaches the disk shortly after the burst ends.
	s.armTimer()
}

// markResume records the resume intent of a parked task.
func (s *runStore) markResume(taskID string, in *resumeIntent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if t := s.data.Tasks[taskID]; t != nil {
		t.Resume = in
		s.save()
	}
}

func (s *runStore) removeTask(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if t, ok := s.data.Tasks[taskID]; ok {
		if k := t.key(); k != "" {
			s.data.Threads[k] = time.Now().Unix()
		}
		delete(s.data.Tasks, taskID)
		s.save()
	}
}

// ResumeRuns re-attaches to the runs that were active when the link last stopped. It is
// idempotent and is also triggered by the first hello (activeTasks), so callers need
// not call it, but main may do so right after building the Handler.
func (h *Handler) ResumeRuns() {
	s := h.runs()
	s.mu.Lock()
	s.load()
	if s.resumed {
		s.mu.Unlock()
		return
	}
	s.resumed = true
	var saved []*savedTask
	for _, t := range s.data.Tasks {
		c := *t
		saved = append(saved, &c)
	}
	s.mu.Unlock()
	defer h.startTaskProviderSweep() // after re-attaching: resumed tasks count as running
	if h.Agent == nil {
		return
	}
	sort.Slice(saved, func(i, j int) bool { return saved[i].StartedAt < saved[j].StartedAt })
	for _, st := range saved {
		if st.Resume != nil {
			h.resumeSaved(st) // drain.go: parked for an update before the restart
			continue
		}
		t := &taskState{
			taskID: st.TaskID, threadID: st.ThreadID, sessionKey: st.SessionKey, mode: st.Mode, model: st.Model, runID: st.RunID,
			messageID: firstNonEmpty(st.MessageID, "m_"+st.TaskID), lastSeq: st.LastSeq,
			approvals: map[string]pendingControl{}, stepTitle: map[string]string{},
			workDir: st.WorkDir, reportKey: st.ReportKey, routineKey: st.RoutineKey, bypass: st.Bypass,
		}
		h.mu.Lock()
		if h.tasks == nil {
			h.tasks = map[string]*taskState{}
		}
		if _, dup := h.tasks[st.TaskID]; dup {
			h.mu.Unlock()
			continue
		}
		h.tasks[st.TaskID] = t
		h.mu.Unlock()
		h.Log.Info("re-attaching to a run", "task_id", st.TaskID, "run_id", st.RunID, "last_seq", st.LastSeq)
		h.startTaskAux(t)
		go h.resumeRun(t)
	}
}

func (h *Handler) resumeRun(t *taskState) {
	ctx, cancel := context.WithTimeout(h.base(), 20*time.Second)
	st, err := h.Agent.Status(ctx, t.runID)
	cancel()
	if err != nil {
		var ae *hermes.APIError
		if asAPIError(err, &ae) && ae.Status == 404 {
			h.finish(t, "failed", "", "the agent no longer has this run (it was restarted or reset)")
			return
		}
		// Agent not reachable yet (it restarts with the link): streamRun retries.
	} else {
		h.syncPending(t, st)
	}
	h.send(TypeEvent, h.taskEvent(t, "running", ""))
	h.streamRun(t)
}

// activeTasks returns the hub task ids this link is running (sorted). The first call
// (the first hello) re-attaches runs from before a restart so they are listed.
func (h *Handler) activeTasks() []string {
	h.ResumeRuns()
	h.mu.Lock()
	ids := make([]string, 0, len(h.tasks))
	for id := range h.tasks {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	sort.Strings(ids)
	return ids
}
