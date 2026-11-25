package contracts

import (
	"context"
	"time"
)

// Gateway bots (Phase 7 of the bot-first plan): which of the user's bots
// answers on a chat app (Telegram, Discord, Slack) set up on one of the user's
// servers. The chat apps run inside the server's agent, so the hub pushes the
// chosen bot's identity to that server (httpapi/gatewaybots.go). No row means
// the user's default bot answers.

// GatewayPlatforms are the chat apps a bot can be chosen for.
var GatewayPlatforms = []string{"telegram", "discord", "slack"}

// ValidGatewayPlatform reports whether p is one of GatewayPlatforms.
func ValidGatewayPlatform(p string) bool {
	for _, x := range GatewayPlatforms {
		if x == p {
			return true
		}
	}
	return false
}

// GatewayBot is the user's choice of the bot that answers on Platform of one server.
type GatewayBot struct {
	UserID    string
	NodeID    string
	Platform  string
	BotID     string
	UpdatedAt time.Time
}

// GatewayBotStore persists the choices. It is OPTIONAL like BotRuleStore:
// callers type-assert. Every method is scoped to the user. The stores do not
// check that the bot or the node exists (the HTTP layer does); a choice that
// points at a missing or archived bot is read as "default bot".
type GatewayBotStore interface {
	// ListGatewayBots returns the user's choices; nodeID "" = every server.
	ListGatewayBots(ctx context.Context, userID, nodeID string) ([]GatewayBot, error)
	// SetGatewayBot stores (or replaces) the choice for one server's platform.
	SetGatewayBot(ctx context.Context, userID, nodeID, platform, botID string) error
	// DeleteGatewayBot removes the choice (back to the default bot). Removing
	// a choice that does not exist is not an error.
	DeleteGatewayBot(ctx context.Context, userID, nodeID, platform string) error
}
