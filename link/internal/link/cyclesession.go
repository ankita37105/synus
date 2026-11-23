package link

// Per-cycle agent sessions. Hermes keeps one conversation per X-Hermes-Session-Key (the thread
// id), so a mission that ran every cycle in its thread grew one transcript without bound (59K ->
// 250K tokens on a live server, with 300-1400 s model calls). A hub-scheduled cycle
// (run.mission.fresh_session) therefore starts a new transcript: the run body names a new
// session_id and sends no history; the mission block in the run instructions (goal, last report,
// team notes, tracker and working folder) is the handoff. The header key stays the thread id, so
// memory scope, the cron origin thread and the bypass grant are unchanged.
//
// The thread then remembers that session: every later run of the thread (a user message between
// cycles, a mission turn) names it too, so it lands in the latest cycle's conversation. Threads
// that never ran a fresh cycle keep the old behaviour (no session_id: the agent resolves the key).

import (
	"strings"

	"github.com/synus/link/internal/hermes"
)

const maxCycleSessionID = 160

// cycleSessionID is the agent session id of a fresh mission cycle: deterministic per task (a
// retried start lands in the same session), only [A-Za-z0-9_-].
func cycleSessionID(threadID, taskID string) string {
	safe := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				return r
			}
			return '-'
		}, s)
	}
	id := "synus_" + safe(threadID) + "_" + safe(taskID)
	if len(id) > maxCycleSessionID {
		id = id[:maxCycleSessionID]
	}
	return id
}

// freshCycle reports whether the run starts a new agent session (hub-scheduled mission cycle).
func freshCycle(d RunData) bool {
	return d.Mission != nil && d.Mission.FreshSession && d.TaskID != "" && d.ThreadID != ""
}

// threadSession is the agent session the thread's runs continue ("" = resolve by key).
func (s *runStore) threadSession(threadID string) string {
	if threadID == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	return s.data.Sessions[threadID]
}

// setThreadSession makes sid the session the thread's later runs continue.
func (s *runStore) setThreadSession(threadID, sid string) {
	if threadID == "" || sid == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if s.data.Sessions[threadID] == sid {
		return
	}
	s.data.Sessions[threadID] = sid
	s.save()
}

// runSession picks the session of a run: a new one for a fresh cycle, else the thread's latest
// cycle session ("" when it has none). fresh reports a fresh cycle (no history is sent).
func (s *runStore) runSession(d RunData) (sid string, fresh bool) {
	if freshCycle(d) {
		return cycleSessionID(d.ThreadID, d.TaskID), true
	}
	return s.threadSession(d.ThreadID), false
}

// buildRunRequestFor is buildRunRequestOpts with the run's session applied (see top).
func (s *runStore) buildRunRequestFor(d RunData) (hermes.RunRequest, error) {
	sid, fresh := s.runSession(d)
	rr, err := buildRunRequestOpts(d, fresh || s.hasThread(d.ThreadID))
	if err != nil {
		return rr, err
	}
	rr.SessionID = sid
	return rr, nil
}

// noteRunSession records a started fresh cycle's session as the thread's current one.
func (s *runStore) noteRunSession(d RunData, rr hermes.RunRequest) {
	if freshCycle(d) && rr.SessionID != "" {
		s.setThreadSession(d.ThreadID, rr.SessionID)
	}
}
