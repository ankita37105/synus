package httpapi

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Hub-run (cloud) tasks survive a redeploy: on shutdown the cloud agent leaves an interrupted task
// unfinished and marked (cloudagent ended, InterruptedMarker), and the new hub process continues the
// marked tasks here,
// with a note telling the model to pick up where it stopped. Server tasks need nothing: they keep
// running on their servers and the link re-attaches (linkhub reconcile).

// cloudResumeWindow: tasks older than this are not continued (the user moved on); they are closed.
var cloudResumeWindow = 6 * time.Hour

// cloudResumeDelay lets the hub finish starting (links reconnect, keys load) before resuming.
var cloudResumeDelay = 4 * time.Second

const cloudResumeBatch = 500

// testServerHook lets tests reach the *server behind New's handler. Nil in production.
var testServerHook func(*server)

// cloudResumeEvery: the scan repeats, so a task the old process pauses after this one booted (a
// rolling deploy stops the old container a little later) is still picked up.
var cloudResumeEvery = 30 * time.Second

// cloudStaleAfter: an unfinished cloud task without the shutdown marker that is older than the
// longest a cloud run may take cannot be running anywhere (the process crashed): it is closed.
var cloudStaleAfter = cloudagent.MaxDuration + 10*time.Minute

func (s *server) startCloudResume() {
	if s.cloud == nil {
		return
	}
	if testServerHook != nil {
		testServerHook(s)
	}
	cs, ok := s.deps.Store.(contracts.CloudOrphanStore)
	if !ok {
		return
	}
	bootAt := time.Now().Truncate(time.Second)
	go func() {
		wait := cloudResumeDelay
		for {
			select {
			case <-time.After(wait):
			case <-s.deps.Link.Done():
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			s.resumeCloudTasks(ctx, cs, bootAt)
			cancel()
			wait = cloudResumeEvery
		}
	}()
}

// resumeCloudTasks continues the cloud tasks a hub shutdown paused (error InterruptedMarker,
// status still unfinished) and closes leftovers that cannot be running any more. Tasks running
// in this process, and unmarked recent ones (maybe still running in another process during a
// rolling deploy), are left alone. bootAt is this process's start: an unmarked task from before
// it is a crash leftover once it is older than cloudStaleAfter.
func (s *server) resumeCloudTasks(ctx context.Context, cs contracts.CloudOrphanStore, bootAt time.Time) {
	now := time.Now()
	list, err := cs.ListUnfinishedCloudTasks(ctx, now.Add(-24*time.Hour), cloudResumeBatch)
	if err != nil {
		log.Printf("httpapi: resume cloud tasks: %v", err)
		return
	}
	cutoff := now.Add(-cloudResumeWindow)
	resuming := map[string]bool{} // task id -> continued in this pass
	var todo []contracts.Task
	for _, t := range list {
		if s.cloud.Running(t.ID) {
			continue
		}
		if t.Error != cloudagent.InterruptedMarker {
			if t.StartedAt.Before(bootAt) && now.Sub(t.StartedAt) > cloudStaleAfter {
				s.closeOrphan(ctx, t, contracts.TaskFailed, "Synus restarted while this task was running")
			}
			continue
		}
		if t.StartedAt.Before(cutoff) {
			s.closeOrphan(ctx, t, contracts.TaskFailed, "Synus restarted and this task was too old to continue")
			continue
		}
		resuming[t.ID] = true
		todo = append(todo, t)
	}
	resumed := 0
	for _, t := range todo {
		// A helper of a cloud task that is continued now: the parent hands out its work again,
		// so this copy is closed instead of running twice.
		if t.ParentTaskID != "" && resuming[t.ParentTaskID] {
			s.closeOrphan(ctx, t, contracts.TaskStopped, "")
			continue
		}
		// The user already sent something newer in this chat (it started its own task): answering
		// the old request now would reply twice.
		if s.newerUserMessage(ctx, t) {
			s.closeOrphan(ctx, t, contracts.TaskStopped, "")
			continue
		}
		if err := s.resumeCloudTask(ctx, t); err != nil {
			log.Printf("httpapi: continue cloud task %s after restart: %v", t.ID, err)
			s.closeOrphan(ctx, t, contracts.TaskFailed, "Synus restarted and could not continue this task: "+err.Error())
			continue
		}
		resumed++
	}
	if resumed > 0 {
		log.Printf("httpapi: continued %d cloud task(s) after the restart", resumed)
	}
}

// newerUserMessage reports whether the task's chat has a user message for another task written
// after this task started.
func (s *server) newerUserMessage(ctx context.Context, t contracts.Task) bool {
	if t.ThreadID == "" {
		return false
	}
	msgs, err := s.deps.Store.ListMessages(ctx, t.UserID, t.ThreadID)
	if err != nil {
		return false
	}
	for _, m := range msgs {
		if m.Role == "user" && m.TaskID != t.ID && m.TaskID != "" && m.CreatedAt.After(t.StartedAt) {
			return true
		}
	}
	return false
}

// resumeCloudTask starts the paused task again with the model chosen the way a chat message
// picks it (pool aliases, key fallbacks, Auto), its project's context and usage metering.
func (s *server) resumeCloudTask(ctx context.Context, t contracts.Task) error {
	m := cloudMsg{content: t.Title, mode: t.Mode, model: t.Model, secretID: t.ModelSecretID}
	projectID := ""
	if th, err := s.deps.Store.GetThread(ctx, t.UserID, t.ThreadID); err == nil {
		m.thread = th
		if th.ProjectID != "" {
			if p, err := s.deps.Store.GetProject(ctx, t.UserID, th.ProjectID); err == nil {
				m.project = &p
				projectID = p.ID
			}
		}
	}
	res, cerr := s.resolveCloudModel(ctx, t.UserID, m, false)
	if cerr != nil {
		return errors.New(cerr.msg)
	}
	if s.cloud.Active(t.UserID) >= cloudagent.MaxPerUser {
		return errors.New("too many cloud tasks are running")
	}
	in := cloudagent.Input{Task: t, Client: res.client, Model: res.model, ProjectID: projectID, Fallbacks: res.fallbacks,
		Auto: res.auto, SkillHints: s.skills.Hints(t.Title, 5), Resumed: true}
	return s.cloud.Start(s.meterCloudInput(in))
}

// closeOrphan ends an unfinished cloud task the restart will not continue.
func (s *server) closeOrphan(ctx context.Context, t contracts.Task, status, msg string) {
	now := time.Now().UTC()
	p := contracts.TaskPatch{Status: &status, FinishedAt: &now}
	if msg != "" {
		p.Error = &msg
	}
	nt, err := s.deps.Store.UpdateTask(ctx, t.UserID, t.ID, p)
	if err != nil {
		return
	}
	s.deps.Link.Emit(ctx, t.UserID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
	if s.orch != nil && contracts.TaskTerminal(nt.Status) && nt.NodeID == cloudagent.NodeID {
		s.orch.CloudTaskFinished(nt)
	}
}
