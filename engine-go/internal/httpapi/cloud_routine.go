package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/wire"
)

// StartRoutineTask implements orch.CloudRunner: it starts the routine task t
// (queued, NodeID "cloud", user message saved by orch) on the built-in agent.
// t.Model "" or "auto" lets the hub choose the model (the same resolution as a
// chat message); the chosen model is written back to the task.
func (s *server) StartRoutineTask(ctx context.Context, t contracts.Task) error {
	if s.cloud == nil || s.deps.HubKeys == nil {
		return errors.New("Synus cloud is not enabled on this hub")
	}
	userID := t.UserID
	model := strings.TrimSpace(t.Model)
	if model == "" {
		model = llm.AutoModel
	}
	res, cerr := s.resolveCloudModel(ctx, userID, cloudMsg{content: t.Prompt, mode: t.Mode, model: model, secretID: t.ModelSecretID}, false)
	if cerr != nil {
		return errors.New(cerr.msg)
	}
	if s.cloud.Active(userID) >= cloudagent.MaxPerUser {
		return fmt.Errorf("%d cloud tasks are already running", cloudagent.MaxPerUser)
	}
	if res.model != t.Model {
		m := res.model
		if nt, err := s.deps.Store.UpdateTask(ctx, userID, t.ID, contracts.TaskPatch{Model: &m}); err == nil {
			t = nt
		} else {
			t.Model = m
		}
		wt := wire.TaskOf(t)
		wt.Auto = res.auto
		s.deps.Link.Emit(ctx, userID, t.ThreadID, wire.KindTaskUpdate, wt)
	}
	in := cloudagent.Input{Task: t, Client: res.client, Model: res.model, Fallbacks: res.fallbacks, Auto: res.auto,
		SkillHints: s.skills.Hints(t.Prompt, 5)}
	if err := s.cloud.Start(s.meterCloudInput(in)); err != nil {
		s.failCloudTask(userID, t, "could not start the task")
		return fmt.Errorf("could not start the cloud run: %w", err)
	}
	return nil
}

// meteredClient counts every model call of a cloud run against the task's bot.
type meteredClient struct {
	llm.Client
	rec func(llm.Usage)
}

func (m meteredClient) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	msg, u, err := m.Client.Stream(ctx, req, onDelta)
	m.rec(u)
	return msg, u, err
}

// meterCloudInput wraps the run's clients so each call is added to the bot's
// usage (contracts.BotUsageStore). A store without it leaves the input as is.
func (s *server) meterCloudInput(in cloudagent.Input) cloudagent.Input {
	us, ok := s.deps.Store.(contracts.BotUsageStore)
	if !ok {
		return in
	}
	userID, botID := in.Task.UserID, in.Task.BotID
	if botID == "" {
		botID = s.defaultBotID(context.Background(), userID)
	}
	rec := func(u llm.Usage) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		day := time.Now().UTC().Format("2006-01-02")
		if _, err := us.AddBotLLMUsage(ctx, userID, botID, day, 1, int64(u.InputTokens), int64(u.OutputTokens)); err != nil {
			log.Printf("httpapi: bot usage: %v", err)
		}
	}
	if in.Client != nil {
		in.Client = meteredClient{in.Client, rec}
	}
	fb := make([]cloudagent.Fallback, len(in.Fallbacks))
	for i, f := range in.Fallbacks {
		if f.Client != nil {
			f.Client = meteredClient{f.Client, rec}
		}
		fb[i] = f
	}
	in.Fallbacks = fb
	return in
}
