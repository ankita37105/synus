package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/skills"
	"github.com/synus/hub/internal/tools"
	"github.com/synus/hub/internal/transcribe"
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
	cfg.Transcribe = transcribeResolver(s.deps.Store, s.deps.HubKeys, nil)
	var base func(ctx context.Context, userID string) ([]connectortools.Tool, error)
	if s.deps.Connectors != nil {
		base = func(ctx context.Context, userID string) ([]connectortools.Tool, error) {
			return connectortools.ForUserWith(ctx, s.deps.Connectors, userID, s.deps.ConnectorToolOpts)
		}
	}
	cfg.ConnectorTools = withSkillTools(base, loadSkills())
	s.cloud = cloudagent.New(cfg)
	go func() {
		<-s.deps.Link.Done()
		s.cloud.Close()
	}()
}

// transcribeResolver picks the user's hub-stored model key that can transcribe
// (openai, groq or an OpenAI-compatible custom endpoint): the key used for the
// current run when it qualifies, otherwise the first that does. The key is
// decrypted only for the call. httpClient is for tests (nil: guarded default).
// No usable key (or no decryption support) gives transcribe.ErrNoProvider.
func transcribeResolver(st contracts.Store, keys hubkeys.Resolver, httpClient *http.Client) cloudagent.TranscribeResolver {
	rev, ok := keys.(hubkeys.Revealer)
	if !ok {
		return nil
	}
	return func(ctx context.Context, userID, preferred string) (transcribe.Provider, error) {
		secs, err := st.ListSecrets(ctx, userID)
		if err != nil {
			return transcribe.Provider{}, err
		}
		var order []string
		for _, sc := range secs {
			m := hubkeys.ParseMeta(sc.Meta)
			if sc.Kind != "model" || m.Storage != "hub" || !transcribe.Supported(m.Provider) || m.APIStyle == llm.StyleAnthropic {
				continue
			}
			if sc.ID == preferred {
				order = append([]string{sc.ID}, order...)
			} else {
				order = append(order, sc.ID)
			}
		}
		for _, id := range order {
			m, key, err := rev.Reveal(ctx, userID, id)
			if err != nil || key == "" {
				continue
			}
			return transcribe.Provider{Name: m.Provider, BaseURL: m.BaseURL, APIKey: key, HTTPClient: httpClient}, nil
		}
		return transcribe.Provider{}, transcribe.ErrNoProvider
	}
}

// loadSkills indexes the skill library (SYNUS_SKILLS_DIR; /app/skills in the
// image, ../agent/overlay/skills for local dev). A missing library is not an
// error: the agent just has no skill tools.
func loadSkills() *skills.Index {
	dir := skills.ResolveDir(envcfg.Get("SYNUS_SKILLS_DIR"))
	if dir == "" {
		log.Printf("httpapi: no skills directory found; cloud agent skills are off")
		return nil
	}
	ix, err := skills.Load(dir)
	if err != nil {
		log.Printf("httpapi: load skills from %s: %v", dir, err)
		return nil
	}
	return ix
}

// withSkillTools adds the read-only skill tools to the connector tool source
// (the cloud agent runs them like connector tools without an approval). base
// may be nil. A connector tool with a skill tool's name is dropped.
func withSkillTools(base func(context.Context, string) ([]connectortools.Tool, error), ix *skills.Index) func(context.Context, string) ([]connectortools.Tool, error) {
	st := ix.Tools()
	if len(st) == 0 {
		return base
	}
	extra := make([]connectortools.Tool, 0, len(st))
	for _, t := range st {
		run := t.Run
		extra = append(extra, connectortools.Tool{
			Name: t.Name, Description: t.Description, Params: t.Params,
			Run: func(ctx context.Context, _, _ string, args json.RawMessage) (string, error) { return run(ctx, args) },
		})
	}
	mine := map[string]bool{}
	for _, t := range extra {
		mine[t.Name] = true
	}
	return func(ctx context.Context, userID string) ([]connectortools.Tool, error) {
		var list []connectortools.Tool
		if base != nil {
			var err error
			if list, err = base(ctx, userID); err != nil {
				// The agent drops the whole list on error; a connector
				// failure must not hide the skills.
				log.Printf("httpapi: connector tools: %v", err)
				list = nil
			}
		}
		out := make([]connectortools.Tool, 0, len(list)+len(extra))
		for _, t := range list {
			if !mine[t.Name] {
				out = append(out, t)
			}
		}
		return append(out, extra...), nil
	}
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
