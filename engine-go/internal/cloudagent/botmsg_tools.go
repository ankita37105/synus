package cloudagent

// Bot messaging tools (Phase 3): message_bot and list_bots call the hub's
// orchestrator directly (contracts.BotMessenger), no HTTP. The sender is the
// run's own task, so its bot and hop come from the hub, never from the model.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

const (
	toolMessageBot = "message_bot"
	toolListBots   = "list_bots"
)

func botMsgSpecs() []llm.Tool {
	return []llm.Tool{
		{Name: toolListBots, Description: "List the user's other bots you can message (handle, name, role label; self marks you; in_channel and lead describe this chat when it is a channel).",
			Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		{Name: toolMessageBot, Description: "Send a message to another of the user's bots (by @handle or id) and, by default, get its answer back later as a message in this run. Use it to hand a question or job to the bot that is better placed to do it. Be specific and self-contained: the other bot cannot see this chat. Never put secrets in it. Bots may only exchange a limited number of messages; do not chase endless replies.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string","description":"handle (without @) or id from list_bots"},"text":{"type":"string"},` +
				`"expect_reply":{"type":"boolean","description":"default true; false = fire and forget"},"request_id":{"type":"string","description":"optional key; retrying with the same key never sends twice"}},"required":["to","text"]}`)},
	}
}

// botMsgCall runs a bot messaging tool. handled is false for any other tool name.
func (a *Agent) botMsgCall(ctx context.Context, r *run, name string, args json.RawMessage) (string, bool, error) {
	if name != toolMessageBot && name != toolListBots {
		return "", false, nil
	}
	if a.cfg.BotMsg == nil {
		return "", true, fmt.Errorf("unknown tool %q", name)
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	t := r.in.Task
	switch name {
	case toolListBots:
		list, err := a.cfg.BotMsg.ListBotsFor(ctx, t.UserID, t)
		if err != nil {
			return "", true, errors.New(redact(botMsgErr(err)))
		}
		return jsonText(map[string]any{"bots": list}), true, nil
	default:
		var in struct {
			To          string `json:"to"`
			Text        string `json:"text"`
			ExpectReply *bool  `json:"expect_reply"`
			RequestID   string `json:"request_id"`
		}
		if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.To) == "" || strings.TrimSpace(in.Text) == "" {
			return "", true, errors.New("invalid arguments: expected {to, text, expect_reply?, request_id?}")
		}
		out, err := a.cfg.BotMsg.MessageBot(ctx, contracts.BotMessageIn{UserID: t.UserID, Sender: t, To: in.To, Text: in.Text,
			ExpectReply: in.ExpectReply == nil || *in.ExpectReply, RequestID: in.RequestID})
		if err != nil {
			return "", true, errors.New(redact(botMsgErr(err)))
		}
		return jsonText(map[string]any{"ok": true, "status": out.Status, "link_id": out.LinkID, "task_id": out.TaskID}), true, nil
	}
}

func botMsgErr(err error) string {
	var be *contracts.BotMsgError
	if errors.As(err, &be) {
		return be.Code + ": " + be.Message
	}
	return err.Error()
}
