package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/envcfg"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/llm/pool"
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
	if s.orch != nil && s.deps.Files != nil {
		s.orch.SetFiles(s.deps.Files) // message attachments reach server runs
	}
	if s.orch != nil {
		_ = s.orch.Fleet() // first use sweeps expired resource claims left by a previous run
	}
	if s.orch != nil {
		s.orch.SetScopeMinter(func(in orch.ScopeIn) string {
			return s.mintScopedLLMToken(llmClaims{User: in.UserID, Task: in.TaskID, Node: in.NodeID,
				Secret: in.SecretID, Pool: in.PoolID, Auto: in.Auto, Exp: in.Expires.Unix()})
		})
	}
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
	cfg.BotMsg = s.orch                     // message_bot / list_bots (Phase 3)
	cfg.OnFinish = s.orch.CloudTaskFinished // a bot's answer goes back to its sender
	cfg.ConnectorGate = s.cloudConnectorGate
	if f := s.orch.Fleet(); f != nil {
		cfg.Fleet = f
	}
	var base func(ctx context.Context, userID string) ([]connectortools.Tool, error)
	if s.deps.Connectors != nil {
		base = func(ctx context.Context, userID string) ([]connectortools.Tool, error) {
			return connectortools.ForUserWith(ctx, s.deps.Connectors, userID, s.deps.ConnectorToolOpts)
		}
	}
	s.skills = loadSkills()
	cfg.ConnectorTools = withSkillTools(base, s.skills)
	s.cloud = cloudagent.New(cfg)
	s.orch.SetCloudRunner(s) // routine runs of cloud bots (cloud_routine.go)
	s.orch.SetCloudBotStarter(s.startCloudBotTask)
	s.orch.SetCloudInjector(s.cloud.Inject)
	s.startCloudResume() // cloud tasks a redeploy interrupted continue (cloud_resume.go)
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

// cloudFallback runs the message on the hub when the user has NO server at all
// (cloud-only users) and a hub-stored key. A user who has servers never falls
// back silently: chooseErr answers no_server_ready and the panel asks. It
// reports whether it answered the request.
func (s *server) cloudFallback(w http.ResponseWriter, r *http.Request, m cloudMsg, resolveErr error) bool {
	var oe *orch.Error
	if !errors.As(resolveErr, &oe) || oe.Code != "no_server_available" {
		return false
	}
	return s.cloudPost(w, r, m, true)
}

// cloudPost starts a cloud run for the message and answers the request. With
// fallback set (no usable server) it only proceeds when the user has a
// hub-stored key and otherwise returns false without writing a response.
//
// Model "auto" (or no model when the key has none) lets the hub choose the
// model from all of the user's hub-stored keys (llm.PickAuto) with a fallback
// chain on other models; the task records the concrete model chosen.
func (s *server) cloudPost(w http.ResponseWriter, r *http.Request, m cloudMsg, fallback bool) bool {
	ctx := r.Context()
	userID := userIDFrom(ctx)
	if s.cloud == nil {
		if fallback {
			return false
		}
		writeErrCode(w, http.StatusServiceUnavailable, "cloud_unavailable", "Synus cloud is not enabled on this hub")
		return true
	}
	res, cerr := s.resolveCloudModel(ctx, userID, m, fallback)
	if cerr != nil {
		if fallback && cerr.soft {
			return false
		}
		writeErrCode(w, cerr.status, cerr.code, cerr.msg)
		return true
	}
	client, model, secretID, fallbacks, auto := res.client, res.model, res.secretID, res.fallbacks, res.auto
	if s.cloud.Active(userID) >= cloudagent.MaxPerUser {
		writeErrCode(w, http.StatusTooManyRequests, "too_many_runs", fmt.Sprintf("%d cloud tasks are already running; wait for one to finish", cloudagent.MaxPerUser))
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
		BotID: s.threadBotID(ctx, userID, m.thread), Origin: contracts.OriginUser,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create task")
		return true
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: m.thread.ID, Role: "user", Content: m.content, TaskID: task.ID, CreatedAt: time.Now().UTC(),
		AuthorKind: contracts.AuthorUser}
	if err := s.deps.Store.SaveMessage(ctx, userID, msg); err != nil {
		s.failCloudTask(userID, task, "could not save the message")
		writeErr(w, http.StatusInternalServerError, "could not save message")
		return true
	}
	s.deps.Link.Emit(ctx, userID, m.thread.ID, wire.KindMessage, wire.MessageOf(msg))
	wt := wire.TaskOf(task)
	wt.Auto = auto
	s.deps.Link.Emit(ctx, userID, m.thread.ID, wire.KindTaskUpdate, wt)
	s.orch.IndexMessageAsync(userID, msg)

	in := cloudagent.Input{Task: task, Client: client, Model: model, ProjectID: projectID,
		Fallbacks: fallbacks, Auto: auto, SkillHints: s.skills.Hints(m.content, 5)}
	in = s.meterCloudInput(in)
	if err := s.cloud.Start(in); err != nil {
		s.failCloudTask(userID, task, "could not start the task")
		if errors.Is(err, cloudagent.ErrBusy) {
			writeErrCode(w, http.StatusTooManyRequests, "too_many_runs", fmt.Sprintf("%d cloud tasks are already running; wait for one to finish", cloudagent.MaxPerUser))
		} else {
			writeErr(w, http.StatusInternalServerError, "could not start the task")
		}
		return true
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"message": wire.MessageOf(msg), "task": wt})
	return true
}

// cloudModelRes is the model a cloud run uses.
type cloudModelRes struct {
	client    llm.Client
	model     string
	secretID  string
	fallbacks []cloudagent.Fallback
	auto      bool
}

// cloudModelErr is a model resolution failure. soft ones are swallowed (the
// caller returns false) when resolving for a no-server fallback.
type cloudModelErr struct {
	status    int
	code, msg string
	soft      bool
}

// resolveCloudModel picks the client and model for a cloud run: a pool alias, a
// key (default or m.secretID) with fallbacks, or Auto. It is the model half of
// cloudPost, shared with routine runs.
func (s *server) resolveCloudModel(ctx context.Context, userID string, m cloudMsg, fallback bool) (cloudModelRes, *cloudModelErr) {
	poolRun := false
	model := strings.TrimSpace(m.model)
	auto := strings.EqualFold(model, llm.AutoModel)
	secretID := m.secretID
	var client llm.Client
	var fallbacks []cloudagent.Fallback
	if !auto && model != "" {
		if cp, ok := s.poolByAlias(ctx, userID, model); ok {
			live := s.livePool(ctx, userID, cp)
			first := ""
			for _, pm := range live.Members {
				if pm.Enabled {
					first = pm.SecretID
					break
				}
			}
			if first == "" {
				return cloudModelRes{}, &cloudModelErr{http.StatusBadRequest, "model_unavailable", "that pool has no usable hub-stored key", true}
			}
			// The pool client balances and fails over by itself (before the first
			// delta); the agent's own retry calls Stream again and gets another member.
			client, model, secretID = s.poolClient(userID, live), cp.Alias, first
			poolRun = true
		}
	}
	if !auto && !poolRun {
		if secretID == "" {
			id, ok, err := s.deps.HubKeys.Default(ctx, userID)
			if err != nil {
				log.Printf("httpapi: cloud default key: %v", err)
				return cloudModelRes{}, &cloudModelErr{http.StatusInternalServerError, "internal", "could not load model keys", true}
			}
			if !ok {
				return cloudModelRes{}, &cloudModelErr{http.StatusBadRequest, "no_model", "add a model key first", true}
			}
			secretID = id
		}
		c, defModel, err := s.deps.HubKeys.Client(ctx, userID, secretID)
		switch {
		case err != nil && model == "" && errors.Is(err, hubkeys.ErrNoModel):
			auto = true // the key names no model: let the hub choose
		case err != nil:
			return cloudModelRes{}, &cloudModelErr{http.StatusBadRequest, "model_unavailable", "that model key cannot be used for Synus cloud", false}
		default:
			client = c
			if model == "" {
				model = strings.TrimSpace(defModel)
			}
			if model == "" {
				auto = true
			}
		}
	}
	if !auto && !poolRun {
		// A fixed model still gets somewhere to go when it returns nothing: the
		// other members of a pool that holds it, else the default models of the
		// user's other hub keys.
		client, fallbacks = s.fixedModelFallbacks(ctx, userID, secretID, model, client)
	}
	if auto {
		pick, ok := s.autoModel(ctx, userID, m)
		if !ok {
			return cloudModelRes{}, &cloudModelErr{http.StatusBadRequest, "model_required", "choose a model (Auto found no usable model on your keys)", true}
		}
		client, model, secretID, fallbacks = pick.Client, pick.Model, pick.SecretID, pick.rest
	}
	return cloudModelRes{client: client, model: model, secretID: secretID, fallbacks: fallbacks, auto: auto}, nil
}

// otherKeyFallbacks lists the default model of each of the user's other hub
// keys (no provider calls), at most maxAutoFallbacks, for runs on a fixed model.
func (s *server) otherKeyFallbacks(ctx context.Context, userID, exclude string) []cloudagent.Fallback {
	if s.deps.HubKeys == nil {
		return nil
	}
	secs, err := s.deps.Store.ListSecrets(ctx, userID)
	if err != nil {
		return nil
	}
	var out []cloudagent.Fallback
	for _, sec := range secs {
		if len(out) >= maxAutoFallbacks {
			break
		}
		if sec.Kind != "model" || sec.ID == exclude {
			continue
		}
		m := hubkeys.ParseMeta(sec.Meta)
		if m.Storage != "hub" || strings.TrimSpace(m.DefaultModel) == "" {
			continue
		}
		c, _, err := s.deps.HubKeys.Client(ctx, userID, sec.ID)
		if c == nil || err != nil {
			continue
		}
		out = append(out, cloudagent.Fallback{Client: c, Model: strings.TrimSpace(m.DefaultModel), SecretID: sec.ID})
	}
	return out
}

// maxAutoFallbacks caps the Auto model's fallback chain.
const maxAutoFallbacks = 3

// autoPick is the Auto model's choice for one message.
type autoPick struct {
	cloudagent.Fallback // the chosen client, model and key
	rest                []cloudagent.Fallback
}

// autoModel chooses the model for m from all of the user's hub-stored keys
// (the same listing as GET /api/models): the best usable candidate plus up to
// maxAutoFallbacks others, preferring other keys. ok is false when no key
// yields a usable model.
func (s *server) autoModel(ctx context.Context, userID string, m cloudMsg) (autoPick, bool) {
	entries, err := s.listModels(ctx, userID, true)
	if err != nil {
		log.Printf("httpapi: auto model: list models: %v", err)
		return autoPick{}, false
	}
	cands := make([]llm.Candidate, 0, len(entries))
	for _, e := range entries {
		cands = append(cands, llm.NewCandidate(e.SecretID, e.Provider, e.Model))
	}
	ordered := s.healthyFirst(llm.PickAuto(cands, llm.AutoRequest{Text: m.content, Images: hasImageAttachment(m.content), Mode: m.mode}))
	clients := map[string]llm.Client{}
	bad := map[string]bool{}
	clientFor := func(secretID string) llm.Client {
		if c, ok := clients[secretID]; ok {
			return c
		}
		if bad[secretID] {
			return nil
		}
		c, _, err := s.deps.HubKeys.Client(ctx, userID, secretID)
		// A key without a default model still serves the models it lists.
		if c == nil || (err != nil && !errors.Is(err, hubkeys.ErrNoModel)) {
			bad[secretID] = true
			return nil
		}
		clients[secretID] = c
		return c
	}
	var usable []llm.Candidate
	for _, c := range ordered {
		if clientFor(c.SecretID) != nil {
			usable = append(usable, c)
		}
	}
	if len(usable) == 0 {
		return autoPick{}, false
	}
	fb := func(c llm.Candidate) cloudagent.Fallback {
		return cloudagent.Fallback{Client: pool.Track(clients[c.SecretID], s.poolHealth(), pool.Deployment{SecretID: c.SecretID, Model: c.Model}),
			Model: c.Model, SecretID: c.SecretID}
	}
	pick := autoPick{Fallback: fb(usable[0])}
	for _, c := range llm.FallbackChain(usable, maxAutoFallbacks) {
		pick.rest = append(pick.rest, fb(c))
	}
	return pick, true
}

var attachedImageRe = regexp.MustCompile(`(?i)\[Attached file: [^\]]*?\.(png|jpe?g|gif|webp|bmp|tiff?) \(file_id: [A-Za-z0-9_-]{1,64}\)\]`)

// hasImageAttachment reports whether the message references an uploaded image
// (the web app appends "[Attached file: name (file_id: id)]" lines).
func hasImageAttachment(content string) bool { return attachedImageRe.MatchString(content) }

// cloudInject hands a message for a thread with a live cloud run to that run
// instead of starting a second one: the message is saved on the running task,
// shown to the user's clients, and answered by the run at its next turn. It
// reports whether it answered the request (202 {message, task}).
func (s *server) cloudInject(w http.ResponseWriter, r *http.Request, nodeID string, m cloudMsg) bool {
	switch strings.TrimSpace(nodeID) {
	case "", "auto", cloudagent.NodeID:
	default:
		return false // aimed at a specific server: a separate task there
	}
	if s.cloud == nil {
		return false
	}
	taskID, ok := s.cloud.ActiveForThread(m.thread.ID)
	if !ok {
		return false
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	task, err := s.deps.Store.GetTask(ctx, userID, taskID)
	if err != nil || task.ThreadID != m.thread.ID || contracts.TaskTerminal(task.Status) {
		return false
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: m.thread.ID, Role: "user", Content: m.content, TaskID: task.ID, CreatedAt: time.Now().UTC(),
		AuthorKind: contracts.AuthorUser}
	if !s.cloud.Inject(task.ID, msg) {
		return false // the run is finishing: start a new one
	}
	if err := s.deps.Store.SaveMessage(ctx, userID, msg); err != nil {
		// The run already has it and will answer; only the history misses it.
		// Still answer 202: an error would make the client resend it and the
		// run would see the message twice.
		log.Printf("httpapi: save injected message: %v", err)
	} else {
		s.orch.IndexMessageAsync(userID, msg)
	}
	s.deps.Link.Emit(ctx, userID, m.thread.ID, wire.KindMessage, wire.MessageOf(msg))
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

// healthyFirst moves candidates whose key/model is in cooldown (rate limited,
// failing, auth failed) behind the healthy ones, keeping the order otherwise.
// Auto is a built-in pool over PickAuto/FallbackChain that shares its health
// with the user's own pools.
func (s *server) healthyFirst(ordered []llm.Candidate) []llm.Candidate {
	h := s.poolHealth()
	healthy := make([]llm.Candidate, 0, len(ordered))
	var cooling []llm.Candidate
	for _, c := range ordered {
		if h.Cooling(pool.Deployment{SecretID: c.SecretID, Model: c.Model}) {
			cooling = append(cooling, c)
		} else {
			healthy = append(healthy, c)
		}
	}
	return append(healthy, cooling...)
}

// fixedModelFallbacks builds the fallback chain of a run on a fixed (key,
// model): the other members of the first pool that holds it (healthy ones
// first), else the default models of the user's other hub keys. The primary
// client (and every fallback) reports its outcomes to the shared pool health.
func (s *server) fixedModelFallbacks(ctx context.Context, userID, secretID, model string, primary llm.Client) (llm.Client, []cloudagent.Fallback) {
	h := s.poolHealth()
	dep := pool.Deployment{SecretID: secretID, Model: model}
	primary = pool.Track(primary, h, dep)
	if ps := s.poolStore(); ps != nil {
		if pools, err := ps.ListPools(ctx, userID); err == nil {
			for _, cp := range pools {
				live := s.livePool(ctx, userID, cp)
				if !live.Contains(dep) {
					continue
				}
				var out []cloudagent.Fallback
				for _, m := range live.Others(dep) {
					if len(out) >= maxAutoFallbacks {
						break
					}
					c, err := hubkeys.ClientFor(ctx, s.deps.HubKeys, userID, m.SecretID)
					if c == nil || err != nil {
						continue
					}
					out = append(out, cloudagent.Fallback{Client: pool.Track(c, h, m.Deployment), Model: m.Model, SecretID: m.SecretID})
				}
				if len(out) > 0 {
					return primary, out
				}
			}
		}
	}
	return primary, s.otherKeyFallbacks(ctx, userID, secretID)
}
