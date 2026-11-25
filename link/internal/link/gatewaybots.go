package link

import (
	"encoding/json"
	"errors"
	"strings"
)

// Gateway bots (Phase 7, CapGatewayBots). The agent's own chat apps (Telegram, Discord, Slack) run
// inside Hermes on this server, not through the hub, so they never get run.bot. Instead the hub
// pushes the bot that answers on each chat app as the agent config key synus.gateway_bots:
//
//	hub -> link: {"telegram": {"id","handle","name","label","instructions","rules"}, ...}
//	link -> config.yaml (synus.gateway_bots): {"telegram": {"bot_id","name","prompt"}, ...}
//
// The link renders prompt with addBotBlock, the same text a hub run gets, so one bot reads the same
// on every route. The agent's gateway (gateway/synus_gateway_bot.py) appends it to the session's
// system prompt. Changing it does not restart the agent: the gateway re-reads config.yaml when
// its mtime changes.

const gatewayBotsKey = "synus.gateway_bots"

var gatewayBotPlatforms = map[string]bool{"telegram": true, "discord": true, "slack": true}

// maxGatewayBots bounds the entries (one per chat app).
const maxGatewayBots = 8

// gatewayBotIn is one hub-form entry.
type gatewayBotIn struct {
	ID           string `json:"id"`
	Handle       string `json:"handle"`
	Name         string `json:"name"`
	Label        string `json:"label"`
	Instructions string `json:"instructions"`
	Rules        string `json:"rules"`
}

var errGatewayBots = errors.New("invalid synus.gateway_bots value")

// renderGatewayBots turns the hub's value into the form kept in config.yaml. null or {} clears it.
func renderGatewayBots(raw json.RawMessage) (json.RawMessage, error) {
	if s := strings.TrimSpace(string(raw)); s == "null" || s == "" {
		return json.RawMessage(`{}`), nil
	}
	var in map[string]gatewayBotIn
	if err := json.Unmarshal(raw, &in); err != nil || len(in) > maxGatewayBots {
		return nil, errGatewayBots
	}
	out := map[string]map[string]string{}
	for platform, b := range in {
		if !gatewayBotPlatforms[platform] {
			return nil, errGatewayBots
		}
		rb := &RunBot{ID: cleanLine(b.ID, 128), Handle: b.Handle, Name: b.Name, Label: b.Label,
			Instructions: b.Instructions, Rules: b.Rules}
		if rb.ID == "" {
			return nil, errGatewayBots
		}
		var sb strings.Builder
		addBotBlock(&sb, rb, false)
		prompt := strings.TrimSpace(sb.String())
		if prompt == "" {
			continue // an unnamed bot with no job: the agent's own identity stands
		}
		out[platform] = map[string]string{
			"bot_id": rb.ID,
			"name":   firstNonEmpty(cleanLine(b.Name, maxBotName), cleanLine(b.Handle, maxBotName)),
			"prompt": prompt,
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, errGatewayBots
	}
	return b, nil
}

// prepareGatewayBots replaces the hub form of synus.gateway_bots in values (in place) with the
// stored form. It reports whether the key was present.
func prepareGatewayBots(values map[string]json.RawMessage) (bool, error) {
	raw, ok := values[gatewayBotsKey]
	if !ok {
		return false, nil
	}
	stored, err := renderGatewayBots(raw)
	if err != nil {
		return true, err
	}
	values[gatewayBotsKey] = stored
	return true, nil
}

// noRestartKeys reports whether every applied key is one that needs no agent restart.
func noRestartKeys(applied []string) bool {
	if len(applied) == 0 {
		return false
	}
	for _, k := range applied {
		if k != gatewayBotsKey {
			return false
		}
	}
	return true
}
