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
	toolCreateBot  = "create_bot"
)

// botsVsHelpersNote tells the model when to make bots and when to use helpers.
const botsVsHelpersNote = "\nBots and helpers: when the owner asks for bots (e.g. \"create bots\", \"a team of bots\", \"bots that share the work\"), first call list_bots and reuse fitting ones, " +
	"then create the missing ones with create_bot (name, role, instructions, first task) and hand them work with message_bot; split the work so each bot owns a distinct part and reports back. " +
	"Bots are permanent teammates in the owner's sidebar. Temporary helper sub-agents are only for short sub-steps inside your own task - never use helpers when the owner asked for bots.\n"

func botMsgSpecs() []llm.Tool {
	return []llm.Tool{
		{Name: toolCreateBot, Description: "Create a new persistent bot (a permanent teammate in the owner's sidebar with its own chat and memory) and optionally give it a first task. Use when the owner asks for bots or a team; reuse existing bots (list_bots) first.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"1-40 characters"},"role":{"type":"string","description":"short role chip, up to 24 characters"},` +
				`"instructions":{"type":"string","description":"the bot's standing job description"},"task":{"type":"string","description":"optional first task; the bot starts at once and its answer comes back to you"},` +
				`"request_id":{"type":"string","description":"optional key; retrying with the same key never creates twice"}},"required":["name"]}`)},
		{Name: toolListBots, Description: "List the user's other bots you can message (handle, name, role label; self marks you; in_channel and lead describe this chat when it is a channel).",
			Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
		{Name: toolMessageBot, Description: "Send a message to another of the user's bots (by @handle or id) and, by default, get its answer back later as a message in this run. Use it to hand a question or job to the bot that is better placed to do it. Be specific and self-contained: the other bot cannot see this chat. Never put secrets in it. Bots may only exchange a limited number of messages; do not chase endless replies.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string","description":"handle (without @) or id from list_bots"},"text":{"type":"string"},` +
				`"expect_reply":{"type":"boolean","description":"default true; false = fire and forget"},"request_id":{"type":"string","description":"optional key; retrying with the same key never sends twice"}},"required":["to","text"]}`)},
	}
}

// botMsgCall runs a bot messaging tool. handled is false for any other tool name.
func (a *Agent) botMsgCall(ctx context.Context, r *run, name string, args json.RawMessage) (string, bool, error) {
	if name != toolMessageBot && name != toolListBots && name != toolCreateBot {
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
	case toolCreateBot:
		var in struct {
			Name         string `json:"name"`
			Role         string `json:"role"`
			Instructions string `json:"instructions"`
			Task         string `json:"task"`
			RequestID    string `json:"request_id"`
		}
		if json.Unmarshal(args, &in) != nil || strings.TrimSpace(in.Name) == "" {
			return "", true, errors.New("invalid arguments: expected {name, role?, instructions?, task?, request_id?}")
		}
		out, err := a.cfg.BotMsg.CreateBotFor(ctx, contracts.BotCreateIn{UserID: t.UserID, SenderTask: t, Name: in.Name, Label: in.Role,
			Instructions: in.Instructions, Task: in.Task, RequestID: in.RequestID})
		if err != nil {
			return "", true, errors.New(redact(botMsgErr(err)))
		}
		res := map[string]any{"ok": true, "bot": map[string]any{"id": out.Bot.ID, "handle": out.Bot.Handle, "name": out.Bot.Name, "label": out.Bot.Label},
			"delivered": out.Delivered, "duplicate": out.Duplicate}
		if out.TaskID != "" {
			res["task_id"] = out.TaskID
		}
		if out.TaskErr != "" {
			res["task_error"] = out.TaskErr
		}
		return jsonText(res), true, nil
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
