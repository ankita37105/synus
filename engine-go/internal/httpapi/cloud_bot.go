package httpapi

import (
	"context"
	"errors"
	"strings"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
)

// startCloudBotTask starts an already created (queued) cloud task of a bot: a
// bot message to a bot that runs in the Synus cloud, or a channel message to one.
// The model is the task's key and model when set, else the user's default hub
// key, else Auto.
func (s *server) startCloudBotTask(ctx context.Context, t contracts.Task) error {
	if s.cloud == nil || s.deps.HubKeys == nil {
		return errors.New("Synus cloud is not enabled on this hub")
	}
	userID := t.UserID
	cm := cloudMsg{content: t.Title, mode: t.Mode}
	var (
		client    llm.Client
		fallbacks []cloudagent.Fallback
		secretID  = t.ModelSecretID
		model     = strings.TrimSpace(t.Model)
		auto      = strings.EqualFold(model, llm.AutoModel)
	)
	if !auto {
		if secretID == "" {
			id, ok, err := s.deps.HubKeys.Default(ctx, userID)
			if err != nil || !ok {
				return errors.New("add a model key first")
			}
			secretID = id
		}
		c, def, err := s.deps.HubKeys.Client(ctx, userID, secretID)
		switch {
		case err != nil && errors.Is(err, hubkeys.ErrNoModel) && model == "":
			auto = true
		case err != nil:
			return errors.New("that model key cannot be used for Synus cloud")
		default:
			client = c
			if model == "" {
				model = strings.TrimSpace(def)
			}
			if model == "" {
				auto = true
			}
		}
		if !auto {
			client, fallbacks = s.fixedModelFallbacks(ctx, userID, secretID, model, client)
		}
	}
	if auto {
		pick, ok := s.autoModel(ctx, userID, cm)
		if !ok {
			return errors.New("Auto found no usable model on your keys")
		}
		client, model, secretID, fallbacks = pick.Client, pick.Model, pick.SecretID, pick.rest
	}
	if s.cloud.Active(userID) >= cloudagent.MaxPerUser {
		return errors.New("too many cloud tasks are running")
	}
	return s.cloud.Start(cloudagent.Input{Task: t, Client: client, Model: model, Fallbacks: fallbacks, Auto: auto,
		SkillHints: s.skills.Hints(t.Title, 5)})
}
