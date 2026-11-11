package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/tools"
	"github.com/synus/hub/internal/wire"
)

// cloudMsg is a validated message post that may run on the hub's built-in agent.
type cloudMsg struct {
	thread   contracts.Thread
	project  *contracts.Project
	content  string
	mode     string
	secretID string
	model    string
}

// initCloud builds the built-in agent when the hub has model keys (Deps.CloudKeys)
// and the link hub (for events). Without them cloud mode is simply off.
func (s *server) initCloud() {
	if s.deps.HubKeys == nil || s.deps.Link == nil || s.orch == nil {
		return
	}
	tb := s.deps.CloudTools
	if tb == nil {
		tb = tools.NewSet(s.deps.Files, envcfg.Get)
	}
	cfg := cloudagent.Config{
		Store: s.deps.Store, Emit: s.deps.Link, Memory: s.orch, Tools: tb, Files: s.deps.Files,
	}
	if s.deps.Connectors != nil {
		cfg.ConnectorTools = func(ctx context.Context, userID string) ([]connectortools.Tool, error) {
			return connectortools.ForUserWith(ctx, s.deps.Connectors, userID, s.deps.ConnectorToolOpts)
		}
	}
	s.cloud = cloudagent.New(cfg)
	go func() {
		<-s.deps.Link.Done()
		s.cloud.Close()
	}()
}

// cloudRequested reports whether the message must run on the hub: node_id
// "cloud", or no node_id on a thread that belongs to the cloud.
func cloudRequested(nodeID string, thread contracts.Thread) bool {
	nodeID = strings.TrimSpace(nodeID)
	return nodeID == cloudagent.NodeID || (nodeID == "" && thread.NodeID == cloudagent.NodeID && thread.ProjectID == "")
}

// cloudFallback runs the message on the hub when server selection found no
// usable server and the user has a hub-stored key. It reports whether it
// answered the request.
func (s *server) cloudFallback(w http.ResponseWriter, r *http.Request, m cloudMsg, resolveErr error) bool {
	var oe *orch.Error
	if !errors.As(resolveErr, &oe) || oe.Code != "no_server_available" {
		return false
	}
	return s.cloudPost(w, r, m, true)
}

// cloudPost starts a cloud run for the message and answers the request. With
// auto set it only proceeds when the user has a default hub-stored key and
// otherwise returns false without writing a response.
func (s *server) cloudPost(w http.ResponseWriter, r *http.Request, m cloudMsg, auto bool) bool {
	ctx := r.Context()
	userID := userIDFrom(ctx)
	if s.cloud == nil {
		if auto {
			return false
		}
		writeErrCode(w, http.StatusServiceUnavailable, "cloud_unavailable", "Synus cloud is not enabled on this hub")
		return true
	}
	secretID := m.secretID
	if secretID == "" {
		id, ok, err := s.deps.HubKeys.Default(ctx, userID)
		if err != nil {
			log.Printf("httpapi: cloud default key: %v", err)
			if auto {
				return false
			}
			writeErr(w, http.StatusInternalServerError, "could not load model keys")
			return true
		}
		if !ok {
			if auto {
				return false
			}
			writeErrCode(w, http.StatusBadRequest, "no_model", "add a model key first")
			return true
		}
		secretID = id
	}
	client, defModel, err := s.deps.HubKeys.Client(ctx, userID, secretID)
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "model_unavailable", "that model key cannot be used for Synus cloud")
		return true
	}
	model := strings.TrimSpace(m.model)
	if model == "" {
		model = strings.TrimSpace(defModel)
	}
	if model == "" {
		writeErrCode(w, http.StatusBadRequest, "model_required", "choose a model")
		return true
	}
	if s.cloud.Active(userID) >= cloudagent.MaxPerUser {
		writeErrCode(w, http.StatusTooManyRequests, "too_many_runs", "two cloud tasks are already running; wait for one to finish")
		return true
	}

	// Cloud tasks never hold a project lock (they touch no server): the task
	// carries no project, the project's memory context still applies.
	projectID := ""
	if m.project != nil {
		projectID = m.project.ID
	}
	task, err := s.deps.Store.CreateTask(ctx, contracts.Task{
		UserID: userID, ID: randomHex(16), ThreadID: m.thread.ID, NodeID: cloudagent.NodeID, Title: taskTitle(m.content),
		Status: contracts.TaskQueued, Mode: m.mode, Model: model, ModelSecretID: secretID,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create task")
		return true
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: m.thread.ID, Role: "user", Content: m.content, TaskID: task.ID, CreatedAt: time.Now().UTC()}
	if err := s.deps.Store.SaveMessage(ctx, userID, msg); err != nil {
		s.failCloudTask(userID, task, "could not save the message")
		writeErr(w, http.StatusInternalServerError, "could not save message")
		return true
	}
	s.deps.Link.Emit(ctx, userID, m.thread.ID, wire.KindMessage, wire.MessageOf(msg))
	s.deps.Link.Emit(ctx, userID, m.thread.ID, wire.KindTaskUpdate, wire.TaskOf(task))
	s.orch.IndexMessageAsync(userID, msg)

	if err := s.cloud.Start(cloudagent.Input{Task: task, Client: client, Model: model, ProjectID: projectID}); err != nil {
		s.failCloudTask(userID, task, "could not start the task")
		if errors.Is(err, cloudagent.ErrBusy) {
			writeErrCode(w, http.StatusTooManyRequests, "too_many_runs", "two cloud tasks are already running; wait for one to finish")
		} else {
			writeErr(w, http.StatusInternalServerError, "could not start the task")
		}
		return true
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"message": wire.MessageOf(msg), "task": wire.TaskOf(task)})
	return true
}

func (s *server) failCloudTask(userID string, t contracts.Task, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	failed := contracts.TaskFailed
	now := time.Now().UTC()
	if nt, err := s.deps.Store.UpdateTask(ctx, userID, t.ID, contracts.TaskPatch{Status: &failed, Error: &msg, FinishedAt: &now}); err == nil {
		s.deps.Link.Emit(ctx, userID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
	}
}

// stopCloud handles POST /api/tasks/{id}/stop for tasks that run on the hub. It
// reports whether the task was a cloud task (and the response is written).
func (s *server) stopCloud(w http.ResponseWriter, r *http.Request) bool {
	userID := userIDFrom(r.Context())
	t, err := s.deps.Store.GetTask(r.Context(), userID, r.PathValue("id"))
	if err != nil || t.NodeID != cloudagent.NodeID {
		return false // not found / not ours: the regular path answers
	}
	if contracts.TaskTerminal(t.Status) {
		writeErrCode(w, http.StatusConflict, "task_finished", "the task already finished")
		return true
	}
	if s.cloud != nil && s.cloud.Stop(userID, t.ID) {
		w.WriteHeader(http.StatusAccepted)
		return true
	}
	// The run is gone (the hub restarted): close the task here.
	stopped := contracts.TaskStopped
	now := time.Now().UTC()
	nt, err := s.deps.Store.UpdateTask(r.Context(), userID, t.ID, contracts.TaskPatch{Status: &stopped, FinishedAt: &now})
	if err != nil {
		writeErrCode(w, http.StatusConflict, "task_finished", "the task already finished")
		return true
	}
	if s.deps.Link != nil {
		s.deps.Link.Emit(r.Context(), userID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
	}
	w.WriteHeader(http.StatusAccepted)
	return true
}

// StopUser cancels every in-flight cloud run of the user (account deletion)
// and waits briefly for them to wind down, so nothing keeps writing files or
// memory after the purge. It is a no-op when cloud mode is off.
func (s *server) StopUser(ctx context.Context, userID string) {
	if s.cloud == nil {
		return
	}
	if tasks, err := s.deps.Store.ListTasks(ctx, userID, ""); err == nil {
		for _, t := range tasks {
			if t.NodeID == cloudagent.NodeID && !contracts.TaskTerminal(t.Status) {
				s.cloud.Stop(userID, t.ID)
			}
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.cloud.Active(userID) > 0 && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
}
