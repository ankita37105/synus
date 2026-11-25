package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/orch/botrun"
	"github.com/synus/hub/internal/wire"
)

// Gateway bots (Phase 7): which bot answers on Telegram, Discord and Slack.
//
// The chat apps are Hermes platform adapters running on the user's server. A message there never
// goes through the hub's /v1/runs path (no task, no buildRun, no run.bot): Hermes answers it
// locally. So the choice is stored here (contracts.GatewayBotStore, per user, server and
// platform) and PUSHED to the server as the agent config key synus.gateway_bots for a link that
// announced wire.CapGatewayBots. The link renders the bot's name, job and rules into a prompt
// the agent's gateway adds to those sessions. No row = the user's default bot.
//
// The same data scopes the bot's memory: a memory call a gateway session makes (no task, node
// token) names the bot in X-Synus-Bot; memRunBot honours it only for a bot the user chose here
// (gatewayBotAllowed).

func (s *server) gatewayBotStore() (contracts.GatewayBotStore, bool) {
	gs, ok := s.deps.Store.(contracts.GatewayBotStore)
	return gs, ok
}

func (s *server) registerGatewayBots(mux *http.ServeMux) {
	mux.Handle("GET /api/nodes/{id}/gateway-bots", s.auth(http.HandlerFunc(s.handleGetGatewayBots)))
	mux.Handle("PUT /api/nodes/{id}/gateway-bots", s.auth(http.HandlerFunc(s.handlePutGatewayBots)))
}

type gatewayBotView struct {
	Platform string `json:"platform"`
	// BotID/BotName: the bot that answers (the chosen one, else the default bot).
	BotID   string `json:"bot_id"`
	BotName string `json:"bot_name"`
	// Chosen is false when the default bot answers because the user chose none.
	Chosen bool `json:"chosen"`
}

type gatewayBotsReply struct {
	Platforms []gatewayBotView `json:"platforms"`
	// Supported is false for a server whose link is too old to be told (update the server).
	Supported bool `json:"supported"`
}

// effectiveGatewayBots resolves each platform's answering bot: the chosen bot while it exists and
// is not archived, else the user's default bot.
func (s *server) effectiveGatewayBots(ctx context.Context, userID, nodeID string) (map[string]contracts.Bot, map[string]bool, error) {
	bs, ok := s.botStore()
	gs, ok2 := s.gatewayBotStore()
	if !ok || !ok2 {
		return nil, nil, errors.New("bots are not available")
	}
	def, err := bs.DefaultBot(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	rows, err := gs.ListGatewayBots(ctx, userID, nodeID)
	if err != nil {
		return nil, nil, err
	}
	chosen := map[string]string{}
	for _, g := range rows {
		chosen[g.Platform] = g.BotID
	}
	out := map[string]contracts.Bot{}
	picked := map[string]bool{}
	for _, p := range contracts.GatewayPlatforms {
		out[p] = def
		if id := chosen[p]; id != "" {
			if b, err := bs.GetBot(ctx, userID, id); err == nil && b.ArchivedAt == nil {
				out[p], picked[p] = b, true
			}
		}
	}
	return out, picked, nil
}

func (s *server) handleGetGatewayBots(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.config })
	if !ok {
		return
	}
	if _, ok := s.gatewayBotStore(); !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "gateway bots are not available on this hub")
		return
	}
	s.writeGatewayBots(w, r.Context(), userID, n, http.StatusOK, nil)
}

func (s *server) writeGatewayBots(w http.ResponseWriter, ctx context.Context, userID string, n contracts.Node, status int, extra map[string]any) {
	bots, picked, err := s.effectiveGatewayBots(ctx, userID, n.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the chat app bots")
		return
	}
	reply := gatewayBotsReply{Platforms: []gatewayBotView{}, Supported: wire.HasCap(n.Caps, wire.CapGatewayBots)}
	for _, p := range contracts.GatewayPlatforms {
		reply.Platforms = append(reply.Platforms, gatewayBotView{Platform: p, BotID: bots[p].ID, BotName: bots[p].Name, Chosen: picked[p]})
	}
	if len(extra) == 0 {
		writeJSON(w, status, reply)
		return
	}
	writeJSON(w, status, map[string]any{"platforms": reply.Platforms, "supported": reply.Supported, "push": extra})
}

// PUT /api/nodes/{id}/gateway-bots {platform, bot_id}: bot_id "" (or null) goes back to the default bot.
func (s *server) handlePutGatewayBots(w http.ResponseWriter, r *http.Request) {
	userID, n, ok := s.adminNode(w, r, func(l *adminLimiters) Limiter { return l.config })
	if !ok {
		return
	}
	gs, ok := s.gatewayBotStore()
	bs, ok2 := s.botStore()
	if !ok || !ok2 {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "gateway bots are not available on this hub")
		return
	}
	var in struct {
		Platform string  `json:"platform"`
		BotID    *string `json:"bot_id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !contracts.ValidGatewayPlatform(in.Platform) {
		writeErrCode(w, http.StatusBadRequest, "invalid_platform", "platform must be telegram, discord or slack")
		return
	}
	botID := ""
	if in.BotID != nil {
		botID = strings.TrimSpace(*in.BotID)
	}
	if botID == "" {
		if err := gs.DeleteGatewayBot(r.Context(), userID, n.ID, in.Platform); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not save the choice")
			return
		}
	} else {
		b, err := bs.GetBot(r.Context(), userID, botID)
		if err != nil || b.ArchivedAt != nil {
			if err == nil || errors.Is(err, contracts.ErrNotFound) {
				writeErrCode(w, http.StatusNotFound, "not_found", "bot not found")
				return
			}
			writeErr(w, http.StatusInternalServerError, "could not load the bot")
			return
		}
		if err := gs.SetGatewayBot(r.Context(), userID, n.ID, in.Platform, b.ID); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not save the choice")
			return
		}
	}
	log.Printf("audit: node_admin user=%s node=%s gateway_bot platform=%s bot=%s", userID, n.ID, in.Platform, botID)
	// The choice is saved either way; pushing may have to wait (offline) or be impossible (old link).
	state := "pushed"
	if err := s.syncGatewayBots(r.Context(), userID, n); err != nil {
		switch {
		case errors.Is(err, errGatewayOldLink):
			state = "old_link"
		case errors.Is(err, linkhub.ErrOffline):
			state = "offline" // pushed again when the server reconnects
		default:
			log.Printf("gateway bots: node %s: %v", clipLogID(n.ID), err)
			state = "failed"
		}
	}
	s.writeGatewayBots(w, r.Context(), userID, n, http.StatusOK, map[string]any{"state": state})
}

// errGatewayOldLink: the server's link does not know synus.gateway_bots (no CapGatewayBots).
var errGatewayOldLink = errors.New("the server's link does not support chat app bots yet (update the server)")

// gatewayBotsValue is the synus.gateway_bots value for one server: an entry per platform whose
// answering bot has an identity worth pushing (a name other than the default's, a job or rules).
// A platform without an entry answers as the server's own default agent.
func (s *server) gatewayBotsValue(ctx context.Context, userID, nodeID string) (map[string]wire.GatewayBotEntry, error) {
	bots, _, err := s.effectiveGatewayBots(ctx, userID, nodeID)
	if err != nil {
		return nil, err
	}
	rs, _ := s.deps.Store.(contracts.BotRuleStore)
	out := map[string]wire.GatewayBotEntry{}
	for p, b := range bots {
		rules := ""
		if rs != nil {
			if r, err := rs.GetBotRules(ctx, userID, b.ID); err == nil {
				rules = strings.TrimSpace(r.Rules)
				if r := []rune(rules); len(r) > wire.MaxGatewayBotRules {
					rules = string(r[:wire.MaxGatewayBotRules])
				}
			}
		}
		if !botrun.NeedsIdentity(b) && rules == "" {
			continue
		}
		rb := botrun.RunBot(b)
		out[p] = wire.GatewayBotEntry{ID: rb.ID, Handle: rb.Handle, Name: rb.Name, Label: rb.Label,
			Instructions: rb.Instructions, Rules: rules}
	}
	return out, nil
}

// syncGatewayBots pushes the user's chat app bots to one server. It sets the whole value, so a
// platform that went back to the default agent is cleared. An old link (no CapGatewayBots) or an
// offline server returns an error the caller reports; nothing is written then.
func (s *server) syncGatewayBots(ctx context.Context, userID string, n contracts.Node) error {
	if s.deps.Link == nil {
		return errGatewayOldLink
	}
	if !wire.HasCap(n.Caps, wire.CapGatewayBots) || !wire.HasCap(n.Caps, wire.CapAgentConfig) {
		return errGatewayOldLink
	}
	if !s.deps.Link.IsOnline(n.ID) {
		return linkhub.ErrOffline
	}
	mu, _ := gatewaySyncLocks.LoadOrStore(n.ID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	val, err := s.gatewayBotsValue(ctx, userID, n.ID)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(val)
	_, err = s.deps.Link.AgentConfig(ctx, userID, n.ID, wire.AgentConfigData{Op: "set", Values: map[string]json.RawMessage{
		wire.GatewayBotsKey: raw,
	}})
	return err
}

// gatewaySyncLocks serialises the pushes to one server (node id -> *sync.Mutex).
var gatewaySyncLocks sync.Map

const gatewayBotsTimeout = 2 * time.Minute

// pushGatewayBots re-pushes the chat app bots to every online server of the user that can take
// them, in the background. Call it after a bot's name, job, rules or archive state changed. Never
// blocks the caller and never fails it.
func (s *server) pushGatewayBots(ctx context.Context, userID string) {
	if s.deps.Link == nil || userID == "" {
		return
	}
	if _, ok := s.gatewayBotStore(); !ok {
		return
	}
	base := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("gateway bots: sync panicked: %v", r)
			}
		}()
		ctx, cancel := context.WithTimeout(base, gatewayBotsTimeout)
		defer cancel()
		nodes, err := s.deps.Store.ListNodes(ctx, userID)
		if err != nil {
			log.Printf("gateway bots: list nodes: %v", err)
			return
		}
		for _, n := range nodes {
			if !wire.HasCap(n.Caps, wire.CapGatewayBots) || !s.deps.Link.IsOnline(n.ID) {
				continue
			}
			if err := s.syncGatewayBots(ctx, userID, n); err != nil {
				log.Printf("gateway bots: node %s: %v", clipLogID(n.ID), err)
			}
		}
	}()
}

// gatewayBotsHello pushes a server its chat app bots when its link (re)connects, then forwards to
// the next hello hook. A server that was offline when a bot changed catches up here.
func (s *server) gatewayBotsHello(next linkhub.HelloHook) linkhub.HelloHook {
	return func(userID, nodeID string, info linkhub.HelloInfo) {
		if next != nil {
			next(userID, nodeID, info)
		}
		if !wire.HasCap(info.Caps, wire.CapGatewayBots) || !wire.HasCap(info.Caps, wire.CapAgentConfig) {
			return
		}
		if _, ok := s.gatewayBotStore(); !ok {
			return
		}
		defer func() {
			if r := recover(); r != nil {
				log.Printf("gateway bots: hello sync panicked: %v", r)
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), gatewayBotsTimeout)
		defer cancel()
		n, err := s.deps.Store.GetNode(ctx, userID, nodeID)
		if err != nil {
			return
		}
		n.Caps = info.Caps // the hello is the freshest word on what the link understands
		if err := s.syncGatewayBots(ctx, userID, n); err != nil {
			log.Printf("gateway bots: hello node %s: %v", clipLogID(nodeID), err)
		}
	}
}

// gatewayBotScope returns botID when it is a bot a chat app on node n answers as (one the user
// chose there, or the user's default bot, which answers when none is chosen), else "". A node
// cannot name any other bot, so a stray header never opens another bot's private memory.
func (s *server) gatewayBotScope(ctx context.Context, n contracts.Node, botID string) string {
	gs, ok := s.gatewayBotStore()
	if !ok || botID == "" {
		return ""
	}
	if rows, err := gs.ListGatewayBots(ctx, n.UserID, n.ID); err == nil {
		for _, g := range rows {
			if g.BotID == botID {
				return botID
			}
		}
	}
	if bs, ok := s.botStore(); ok {
		if def, err := bs.DefaultBot(ctx, n.UserID); err == nil && def.ID == botID {
			return botID
		}
	}
	return ""
}
