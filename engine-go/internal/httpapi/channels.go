package httpapi

// Channels and bot-to-bot messaging routes (Phase 3,
// docs/specs/PHASE3-BOT-MESSAGING.md sections 4 and 6).
//
// Browser (session auth): /api/channels..., GET /api/bot-links/{id}/exchange.
// Node (run token): POST /api/node/bots/message, GET /api/node/bots/list. The
// sender bot always comes from the run token's task, never from the body.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/templates"
	"github.com/synus/hub/internal/wire"
)

const (
	maxChannelNameLen = 60
	maxChannelMention = contracts.MaxChannelMembers
	botNodeRateLimit  = 120 // bot messaging calls per node per minute
)

func (s *server) registerChannels(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/channels", h(s.handleListChannels))
	mux.Handle("POST /api/channels", h(s.handleCreateChannel))
	mux.Handle("GET /api/channels/{id}", h(s.handleGetChannel))
	mux.Handle("PATCH /api/channels/{id}", h(s.handlePatchChannel))
	mux.Handle("POST /api/channels/{id}/members", h(s.handleAddChannelMember))
	mux.Handle("DELETE /api/channels/{id}/members/{bot_id}", h(s.handleRemoveChannelMember))
	mux.Handle("PUT /api/channels/{id}/lead", h(s.handleSetChannelLead))
	mux.Handle("GET /api/bot-links/{id}/exchange", h(s.handleBotLinkExchange))
	mux.Handle("GET /api/bots/{id}/links", h(s.handleBotPairLinks))

	mux.Handle("POST /api/node/bots/message", s.botNodeAuth(s.handleNodeBotMessage))
	mux.Handle("GET /api/node/bots/list", s.botNodeAuth(s.handleNodeBotList))
	mux.Handle("POST /api/node/bots/create", s.botNodeAuth(s.handleNodeBotCreate))
}

func (s *server) botMsgStore() (contracts.BotMsgStore, bool) {
	ms, ok := s.deps.Store.(contracts.BotMsgStore)
	return ms, ok
}

// needChannels answers 501 when the store has no bot or channel support.
func (s *server) needChannels(w http.ResponseWriter) (contracts.BotStore, contracts.BotMsgStore, bool) {
	bs, ok1 := s.botStore()
	ms, ok2 := s.botMsgStore()
	if !ok1 || !ok2 {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "channels are not available on this hub")
		return nil, nil, false
	}
	return bs, ms, true
}

// ---- views ----

type channelMemberView struct {
	BotID    string        `json:"bot_id"`
	Handle   string        `json:"handle"`
	Name     string        `json:"name"`
	Label    string        `json:"label"`
	Avatar   botAvatarJSON `json:"avatar"`
	Lead     bool          `json:"lead"`
	JoinedAt int64         `json:"joined_at"`
}

type channelView struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	LeadBotID   string              `json:"lead_bot_id"`
	LastPreview string              `json:"last_preview"`
	UpdatedAt   int64               `json:"updated_at"`
	CreatedAt   int64               `json:"created_at"`
	Members     []channelMemberView `json:"members"`
}

func (s *server) channelViewOf(ctx context.Context, bs contracts.BotStore, userID string, t contracts.Thread, members []contracts.ChannelMember) channelView {
	v := channelView{ID: t.ID, Name: t.Title, LastPreview: t.LastPreview, UpdatedAt: t.UpdatedAt.Unix(), CreatedAt: t.CreatedAt.Unix(),
		Members: []channelMemberView{}}
	for _, m := range members {
		b, err := bs.GetBot(ctx, userID, m.BotID)
		if err != nil {
			continue
		}
		bv := toBotView(b)
		v.Members = append(v.Members, channelMemberView{BotID: b.ID, Handle: b.Handle, Name: b.Name, Label: b.Label,
			Avatar: bv.Avatar, Lead: m.IsLead, JoinedAt: m.JoinedAt.Unix()})
		if m.IsLead {
			v.LeadBotID = b.ID
		}
	}
	return v
}

// loadChannel returns the thread (kind channel) and its roster, or writes the error.
func (s *server) loadChannel(w http.ResponseWriter, r *http.Request, ms contracts.BotMsgStore) (contracts.Thread, []contracts.ChannelMember, bool) {
	userID := userIDFrom(r.Context())
	t, err := s.deps.Store.GetThread(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) || (err == nil && t.Kind != contracts.ThreadKindChannel) {
		writeErrCode(w, http.StatusNotFound, "not_found", "channel not found")
		return t, nil, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load channel")
		return t, nil, false
	}
	members, err := ms.ListChannelMembers(r.Context(), userID, t.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load channel")
		return t, nil, false
	}
	return t, members, true
}

func (s *server) channelLine(ctx context.Context, userID, threadID, line string, botIDs ...string) {
	if s.orch == nil {
		return
	}
	s.orch.EmitLine(ctx, userID, threadID, contracts.SystemLine{Line: line, Bots: botIDs}, line)
}

// ---- routes ----

// GET /api/channels
func (s *server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	ts, err := s.deps.Store.ListThreads(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load channels")
		return
	}
	out := []channelView{}
	for _, t := range ts {
		if t.Kind != contracts.ThreadKindChannel {
			continue
		}
		members, err := ms.ListChannelMembers(r.Context(), userID, t.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load channels")
			return
		}
		out = append(out, s.channelViewOf(r.Context(), bs, userID, t, members))
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

// POST /api/channels {name, bot_ids[], lead_bot_id?}
func (s *server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	var in struct {
		Name      string   `json:"name"`
		BotIDs    []string `json:"bot_ids"`
		LeadBotID string   `json:"lead_bot_id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if utf8.RuneCountInString(name) > maxChannelNameLen {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be at most 60 characters")
		return
	}
	var ids []string
	seen := map[string]bool{}
	var bots []contracts.Bot
	for _, id := range in.BotIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		b, err := bs.GetBot(r.Context(), userID, id)
		if err != nil || b.ArchivedAt != nil {
			writeErrCode(w, http.StatusBadRequest, "invalid_bot_id", "no such bot: "+clipText(id, 40))
			return
		}
		seen[id] = true
		ids = append(ids, b.ID)
		bots = append(bots, b)
	}
	if len(ids) == 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_bot_ids", "pick at least one bot")
		return
	}
	if len(ids) > contracts.MaxChannelMembers {
		writeErrCode(w, http.StatusConflict, "channel_full", "a channel holds at most 6 bots")
		return
	}
	lead := ids[0]
	if in.LeadBotID != "" {
		if !seen[in.LeadBotID] {
			writeErrCode(w, http.StatusBadRequest, "invalid_lead", "lead_bot_id must be one of bot_ids")
			return
		}
		lead = in.LeadBotID
	}
	if name == "" {
		var names []string
		for _, b := range bots {
			names = append(names, b.Name)
		}
		name = clipText(strings.Join(names, ", "), maxChannelNameLen)
	}
	t, err := s.deps.Store.CreateThread(r.Context(), userID, contracts.Thread{Title: name, BotID: lead, Kind: contracts.ThreadKindChannel})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create channel")
		return
	}
	order := append([]string{lead}, ids...) // the lead joins first and so becomes lead
	added := map[string]bool{}
	for _, id := range order {
		if added[id] {
			continue
		}
		added[id] = true
		if _, err := ms.AddChannelMember(r.Context(), contracts.ChannelMember{ThreadID: t.ID, UserID: userID, BotID: id}); err != nil {
			log.Printf("httpapi: add channel member: %v", err)
			_ = s.deps.Store.DeleteThread(r.Context(), userID, t.ID)
			writeErr(w, http.StatusInternalServerError, "could not create channel")
			return
		}
	}
	s.channelLine(r.Context(), userID, t.ID, contracts.LineJoined, ids...)
	members, _ := ms.ListChannelMembers(r.Context(), userID, t.ID)
	t, _ = s.deps.Store.GetThread(r.Context(), userID, t.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"channel": s.channelViewOf(r.Context(), bs, userID, t, members)})
}

// GET /api/channels/{id}
func (s *server) handleGetChannel(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	t, members, ok := s.loadChannel(w, r, ms)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": s.channelViewOf(r.Context(), bs, userIDFrom(r.Context()), t, members)})
}

// PATCH /api/channels/{id} {name}
func (s *server) handlePatchChannel(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	var in struct {
		Name *string `json:"name"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	t, members, ok := s.loadChannel(w, r, ms)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > maxChannelNameLen {
			writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be 1-60 characters")
			return
		}
		if err := ms.SetThreadTitle(r.Context(), userID, t.ID, n); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not rename channel")
			return
		}
		t.Title = n
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": s.channelViewOf(r.Context(), bs, userID, t, members)})
}

// POST /api/channels/{id}/members {bot_id}
func (s *server) handleAddChannelMember(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	var in struct {
		BotID string `json:"bot_id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	t, _, ok := s.loadChannel(w, r, ms)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	b, err := bs.GetBot(r.Context(), userID, strings.TrimSpace(in.BotID))
	if err != nil || b.ArchivedAt != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_bot_id", "no such bot")
		return
	}
	before, _ := ms.ListChannelMembers(r.Context(), userID, t.ID)
	_, err = ms.AddChannelMember(r.Context(), contracts.ChannelMember{ThreadID: t.ID, UserID: userID, BotID: b.ID})
	if errors.Is(err, contracts.ErrChannelFull) {
		writeErrCode(w, http.StatusConflict, "channel_full", "a channel holds at most 6 bots")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not add the bot")
		return
	}
	members, _ := ms.ListChannelMembers(r.Context(), userID, t.ID)
	if len(members) != len(before) {
		s.channelLine(r.Context(), userID, t.ID, contracts.LineJoined, b.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": s.channelViewOf(r.Context(), bs, userID, t, members)})
}

// syncChannelLead keeps thread.bot_id equal to the roster's lead.
func (s *server) syncChannelLead(ctx context.Context, ms contracts.BotMsgStore, userID, threadID string, members []contracts.ChannelMember) {
	for _, m := range members {
		if m.IsLead {
			if err := ms.SetThreadBot(ctx, userID, threadID, m.BotID); err != nil {
				log.Printf("httpapi: set channel lead thread bot: %v", err)
			}
			return
		}
	}
}

// DELETE /api/channels/{id}/members/{bot_id}
func (s *server) handleRemoveChannelMember(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	t, members, ok := s.loadChannel(w, r, ms)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	botID := r.PathValue("bot_id")
	var wasLead, found bool
	for _, m := range members {
		if m.BotID == botID {
			found, wasLead = true, m.IsLead
		}
	}
	if !found {
		writeErrCode(w, http.StatusNotFound, "not_found", "that bot is not in the channel")
		return
	}
	if len(members) == 1 {
		writeErrCode(w, http.StatusConflict, "last_member", "a channel needs at least one bot")
		return
	}
	if err := ms.RemoveChannelMember(r.Context(), userID, t.ID, botID); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not remove the bot")
		return
	}
	members, _ = ms.ListChannelMembers(r.Context(), userID, t.ID)
	s.channelLine(r.Context(), userID, t.ID, contracts.LineLeft, botID)
	if wasLead {
		s.syncChannelLead(r.Context(), ms, userID, t.ID, members)
		for _, m := range members {
			if m.IsLead {
				s.channelLine(r.Context(), userID, t.ID, contracts.LineLead, m.BotID)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": s.channelViewOf(r.Context(), bs, userID, t, members)})
}

// PUT /api/channels/{id}/lead {bot_id}
func (s *server) handleSetChannelLead(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	var in struct {
		BotID string `json:"bot_id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	t, _, ok := s.loadChannel(w, r, ms)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	if err := ms.SetChannelLead(r.Context(), userID, t.ID, in.BotID); err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "not_found", "that bot is not in the channel")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not change the lead")
		return
	}
	members, _ := ms.ListChannelMembers(r.Context(), userID, t.ID)
	s.syncChannelLead(r.Context(), ms, userID, t.ID, members)
	s.channelLine(r.Context(), userID, t.ID, contracts.LineLead, in.BotID)
	writeJSON(w, http.StatusOK, map[string]any{"channel": s.channelViewOf(r.Context(), bs, userID, t, members)})
}

// GET /api/bot-links/{id}/exchange: the link, its answers and what followed.
func (s *server) handleBotLinkExchange(w http.ResponseWriter, r *http.Request) {
	_, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	cur := r.PathValue("id")
	for i := 0; i < 32; i++ { // a leaf id shows the whole exchange it belongs to
		l, err := ms.GetBotLink(r.Context(), userID, cur)
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "not_found", "no such exchange")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load the exchange")
			return
		}
		if l.ParentLinkID == "" {
			break
		}
		cur = l.ParentLinkID
	}
	links, err := ms.ListExchange(r.Context(), userID, cur)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the exchange")
		return
	}
	type linkView struct {
		ID        string `json:"id"`
		FromBotID string `json:"from_bot_id"`
		ToBotID   string `json:"to_bot_id"`
		Kind      string `json:"kind"`
		Text      string `json:"text"`
		Status    string `json:"status"`
		CreatedAt int64  `json:"created_at"`
	}
	out := make([]linkView, 0, len(links))
	for _, l := range links {
		out = append(out, linkView{l.ID, l.FromBotID, l.ToBotID, l.Kind, l.Text, l.Status, l.CreatedAt.Unix()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": out})
}

// GET /api/bots/{id}/links?with=<other>[&limit=n]: every message between two of the
// user's bots, both directions, oldest first (the bot-to-bot pair view).
func (s *server) handleBotPairLinks(w http.ResponseWriter, r *http.Request) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	userID := userIDFrom(r.Context())
	a, b := r.PathValue("id"), strings.TrimSpace(r.URL.Query().Get("with"))
	if b == "" || a == b {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "pick another bot with ?with=")
		return
	}
	limit := 500
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			writeErrCode(w, http.StatusBadRequest, "invalid_request", "limit must be 1 to 500")
			return
		}
		limit = n
	}
	for _, id := range []string{a, b} {
		if _, err := bs.GetBot(r.Context(), userID, id); errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "not_found", "bot not found")
			return
		} else if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load the conversation")
			return
		}
	}
	links, err := ms.ListBotLinksBetween(r.Context(), userID, a, b, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the conversation")
		return
	}
	type linkView struct {
		ID        string `json:"id"`
		FromBotID string `json:"from_bot_id"`
		ToBotID   string `json:"to_bot_id"`
		Kind      string `json:"kind"`
		Text      string `json:"text"`
		Status    string `json:"status"`
		CreatedAt int64  `json:"created_at"`
	}
	out := make([]linkView, 0, len(links))
	for _, l := range links {
		out = append(out, linkView{l.ID, l.FromBotID, l.ToBotID, l.Kind, l.Text, l.Status, l.CreatedAt.Unix()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": out})
}

// ---- messages in a channel ----

var mentionRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_@.-])@([A-Za-z0-9][A-Za-z0-9-]{0,39})`)

// everyoneHandles address every member at once ("@everyone", "@all"), unless
// a member's own handle is one of them.
var everyoneHandles = map[string]bool{"everyone": true, "all": true}

// addressedBots returns the members mentioned with @handle (in order of first
// mention, at most 6); every member (lead first) for @everyone / @all; the lead
// when nobody is mentioned.
func addressedBots(content string, members []contracts.ChannelMember, handles map[string]string) []string {
	byHandle := map[string]string{}
	for _, m := range members {
		byHandle[strings.ToLower(handles[m.BotID])] = m.BotID
	}
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] && len(out) < maxChannelMention {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, sm := range mentionRe.FindAllStringSubmatch(content, -1) {
		h := strings.ToLower(strings.TrimRight(sm[1], "-"))
		if id, ok := byHandle[h]; ok {
			add(id)
			continue
		}
		if everyoneHandles[h] {
			for _, m := range members {
				if m.IsLead {
					add(m.BotID)
				}
			}
			for _, m := range members {
				add(m.BotID)
			}
		}
	}
	if len(out) == 0 {
		for _, m := range members {
			if m.IsLead {
				return []string{m.BotID}
			}
		}
		if len(members) > 0 {
			return []string{members[0].BotID}
		}
	}
	return out
}

// postChannelMessage handles POST /api/threads/{id}/messages for a channel: one
// task per addressed bot (@handle), the lead when none is addressed. The user's
// message is saved once.
func (s *server) postChannelMessage(w http.ResponseWriter, r *http.Request, thread contracts.Thread, c cloudMsg, nodeID string) {
	bs, ms, ok := s.needChannels(w)
	if !ok {
		return
	}
	ctx := r.Context()
	userID := userIDFrom(ctx)
	members, err := ms.ListChannelMembers(ctx, userID, thread.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load channel")
		return
	}
	if len(members) == 0 {
		writeErrCode(w, http.StatusConflict, "empty_channel", "the channel has no bots")
		return
	}
	handles := map[string]string{}
	bots := map[string]contracts.Bot{}
	for _, m := range members {
		if b, err := bs.GetBot(ctx, userID, m.BotID); err == nil {
			handles[m.BotID] = b.Handle
			bots[m.BotID] = b
		}
	}
	addressed := addressedBots(c.content, members, handles)
	var pickedBot, pickedReason string
	if !mentionsMember(c.content, handles) {
		prev := ""
		if msgs, err := s.deps.Store.ListMessages(ctx, userID, thread.ID); err == nil {
			prev = prevChannelBot(msgs, time.Now(), 10*time.Minute)
		}
		if id, ok, why := pickResponder(c.content, members, bots, prev); ok {
			addressed, pickedBot, pickedReason = []string{id}, id, why
		}
	}
	s.ensureAutoSource()

	msg := contracts.Message{ID: randomHex(16), ThreadID: thread.ID, Role: "user", Content: c.content, CreatedAt: time.Now().UTC(), AuthorKind: contracts.AuthorUser}
	type failure struct {
		BotID   string `json:"bot_id"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	var (
		tasks    []wire.Task
		failures []failure
		firstErr *orch.Error
		saved    bool
		pending  []contracts.Task // started after the message is saved
		resRoute = map[string]orch.Resolved{}
	)
	save := func(taskID string) bool {
		if saved {
			return true
		}
		msg.TaskID = taskID
		if err := s.deps.Store.SaveMessage(ctx, userID, msg); err != nil {
			return false
		}
		saved = true
		s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindMessage, wire.MessageOf(msg))
		return true
	}

	// A bot that is already working in the channel gets the message as a steer.
	var steerNow []contracts.Task
	var fresh []string
	for _, id := range addressed {
		if t, ok := s.orch.ActiveBotTask(ctx, userID, thread.ID, id); ok {
			steerNow = append(steerNow, t)
		} else {
			fresh = append(fresh, id)
		}
	}
	for _, id := range fresh {
		b, ok := bots[id]
		if !ok {
			continue
		}
		req := strings.TrimSpace(nodeID)
		if req == "" || req == "auto" {
			req = b.NodeID
		}
		var task contracts.Task
		if req == cloudagent.NodeID {
			task = contracts.Task{NodeID: cloudagent.NodeID, Model: c.model, ModelSecretID: c.secretID}
		} else {
			res, err := s.orch.ResolveServer(ctx, orch.ResolveIn{UserID: userID, NodeID: req, SecretID: c.secretID, Model: c.model,
				Text: c.content, Mode: c.mode, Images: hasImageAttachment(c.content)})
			if err != nil {
				var oe *orch.Error
				if errors.As(err, &oe) {
					if firstErr == nil {
						firstErr = oe
					}
					failures = append(failures, failure{id, oe.Code, oe.Message})
				} else {
					failures = append(failures, failure{id, "internal", "could not choose a server"})
				}
				continue
			}
			resRoute[id] = res
			task = contracts.Task{NodeID: res.Node.ID, Model: res.Model, ModelSecretID: res.Secret.ID}
		}
		task.UserID, task.ID, task.ThreadID = userID, randomHex(16), thread.ID
		task.Title, task.Status, task.Mode = taskTitle(c.content), contracts.TaskQueued, c.mode
		task.BotID, task.Origin = id, contracts.OriginUser
		created, err := s.deps.Store.CreateTask(ctx, task)
		if err != nil {
			failures = append(failures, failure{id, "internal", "could not create task"})
			continue
		}
		pending = append(pending, created)
	}
	if len(pending) == 0 && len(steerNow) == 0 {
		if firstErr != nil && len(failures) == len(fresh) {
			s.writeResolveErr(w, r, firstErr)
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not start any bot")
		return
	}
	first := ""
	if len(pending) > 0 {
		first = pending[0].ID
	}
	if !save(first) && len(steerNow) == 0 {
		for _, t := range pending {
			s.failTask(userID, t, "could not save the message")
		}
		writeErr(w, http.StatusInternalServerError, "could not save message")
		return
	}
	if pickedBot != "" && saved && (len(pending) > 0 || len(steerNow) > 0) {
		s.emitPickedLine(ctx, userID, thread.ID, bots[pickedBot], pickedReason, len(pending) == 0)
	}
	for _, t := range pending {
		s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindTaskUpdate, wire.TaskOf(t))
		var cur contracts.Task
		var lerr error
		if t.NodeID == cloudagent.NodeID {
			cur = t
			if lerr = s.startCloudBotTask(ctx, t); lerr != nil {
				s.failCloudTask(userID, t, "could not start the task")
			}
		} else {
			cur, lerr = s.orch.LaunchWith(ctx, t, orch.RunOptions{Models: resRoute[t.BotID].Roster})
		}
		if lerr != nil {
			failures = append(failures, failure{t.BotID, "start_failed", clipText(lerr.Error(), 200)})
			continue
		}
		wt := wire.TaskOf(cur)
		wt.Auto = resRoute[t.BotID].Auto
		tasks = append(tasks, wt)
	}
	for _, t := range steerNow {
		sm := msg
		sm.TaskID = t.ID
		steered, err := s.orch.SteerTask(ctx, userID, t, sm)
		if err != nil || !steered {
			failures = append(failures, failure{t.BotID, "steer_failed", "the bot could not take the message right now"})
			continue
		}
		tasks = append(tasks, wire.TaskOf(t))
	}
	s.orch.IndexMessageAsync(userID, msg)
	out := map[string]any{"message": wire.MessageOf(msg), "tasks": tasks}
	if len(tasks) > 0 {
		out["task"] = tasks[0]
	}
	if len(failures) > 0 {
		out["errors"] = failures
	}
	writeJSON(w, http.StatusAccepted, out)
}

// ---- node routes ----

type botCaller struct {
	node contracts.Node
	task contracts.Task
}

var botNodeLimiters sync.Map // *server -> Limiter

func (s *server) botNodeLimiter() Limiter {
	if v, ok := botNodeLimiters.Load(s); ok {
		return v.(Limiter)
	}
	var l Limiter
	if s.deps.NewLimiter != nil {
		l = s.deps.NewLimiter("node_bots", botNodeRateLimit, time.Minute)
	}
	if l == nil {
		l = newRateLimiter(botNodeRateLimit, time.Minute, nodeLLMRateKeys)
	}
	v, _ := botNodeLimiters.LoadOrStore(s, l)
	return v.(Limiter)
}

// botNodeAuth authenticates the agent of a RUNNING task: the run's scoped LLM
// token (user, node and task from its claims), or the node's legacy LLM token
// plus X-Synus-Task-Id. The sender bot is that task's bot.
func (s *server) botNodeAuth(h func(http.ResponseWriter, *http.Request, botCaller)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			tok = strings.TrimSpace(r.Header.Get("x-api-key"))
		}
		if tok == "" || len(tok) > maxScopedTokenLen {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing model token")
			return
		}
		if s.orch == nil {
			writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "bot messaging is not available on this hub")
			return
		}
		ctx := r.Context()
		var c botCaller
		bad := func() { writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid model token") }
		live := func(t contracts.Task) bool {
			return t.Status == contracts.TaskRunning || t.Status == contracts.TaskWaiting
		}
		if strings.HasPrefix(tok, scopedTokenPrefix) {
			cl, ok := s.parseScopedLLMToken(tok, time.Now())
			if !ok {
				bad()
				return
			}
			t, err := s.deps.Store.GetTask(ctx, cl.User, cl.Task)
			if err != nil || t.NodeID != cl.Node || t.UserID != cl.User {
				bad()
				return
			}
			if !live(t) {
				writeErrCode(w, http.StatusForbidden, "task_not_active", "that task is not running")
				return
			}
			n, err := s.deps.Store.GetNode(ctx, cl.User, cl.Node)
			if err != nil {
				bad()
				return
			}
			c = botCaller{node: n, task: t}
		} else {
			if len(tok) > 256 {
				bad()
				return
			}
			th, ok := s.parseLLMToken(tok)
			if !ok {
				bad()
				return
			}
			n, err := s.deps.Store.NodeByTokenHash(ctx, th)
			if err != nil {
				bad()
				return
			}
			id := strings.TrimSpace(r.Header.Get("X-Synus-Task-Id"))
			if id == "" {
				writeErrCode(w, http.StatusForbidden, "task_required", "send the run's task id or use the run token")
				return
			}
			t, err := s.deps.Store.GetTask(ctx, n.UserID, id)
			if err != nil || t.NodeID != n.ID {
				writeErrCode(w, http.StatusForbidden, "task_not_on_node", "that task does not belong to this server")
				return
			}
			if !live(t) {
				writeErrCode(w, http.StatusForbidden, "task_not_active", "that task is not running")
				return
			}
			c = botCaller{node: n, task: t}
		}
		if s.acct != nil {
			flags, err := s.acct.UserFlags(ctx, c.node.UserID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "could not verify node owner")
				return
			}
			if flags.Suspended {
				writeErrCode(w, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
				return
			}
		}
		if !s.botNodeLimiter().Allow("node:" + c.node.ID) {
			w.Header().Set("Retry-After", "30")
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many bot messages from this server; slow down")
			return
		}
		h(w, r, c)
	})
}

func nodeBotErr(w http.ResponseWriter, err error) {
	var be *contracts.BotMsgError
	if errors.As(err, &be) {
		writeJSON(w, be.Status, map[string]any{"ok": false, "code": be.Code, "error": be.Message})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "code": "internal", "error": "could not send the message"})
}

// POST /api/node/bots/message {to, text, expect_reply?, request_id?}
func (s *server) handleNodeBotMessage(w http.ResponseWriter, r *http.Request, c botCaller) {
	var in struct {
		To          string `json:"to"`
		Text        string `json:"text"`
		ExpectReply *bool  `json:"expect_reply"`
		RequestID   string `json:"request_id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "invalid_request", "error": "invalid JSON body"})
		return
	}
	expect := in.ExpectReply == nil || *in.ExpectReply
	out, err := s.orch.MessageBot(r.Context(), contracts.BotMessageIn{
		UserID: c.node.UserID, Sender: c.task, To: in.To, Text: in.Text, ExpectReply: expect, RequestID: in.RequestID,
	})
	if err != nil {
		nodeBotErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": out.Status, "link_id": out.LinkID, "task_id": out.TaskID})
}

// POST /api/node/bots/create {name, role?, instructions?, task?, request_id?}
// Creates a persistent bot for the owner (see orch.CreateBotFor).
func (s *server) handleNodeBotCreate(w http.ResponseWriter, r *http.Request, c botCaller) {
	var in struct {
		Name         string `json:"name"`
		Role         string `json:"role"`
		Label        string `json:"label"`
		Instructions string `json:"instructions"`
		Task         string `json:"task"`
		RequestID    string `json:"request_id"`
		Template     string `json:"template"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "invalid_request", "error": "invalid JSON body"})
		return
	}
	if in.Role == "" {
		in.Role = in.Label
	}
	out, err := s.orch.CreateBotFor(r.Context(), contracts.BotCreateIn{
		UserID: c.node.UserID, SenderTask: c.task, Name: in.Name, Label: in.Role, Instructions: in.Instructions,
		Task: in.Task, RequestID: in.RequestID, Template: in.Template,
	})
	if err != nil {
		nodeBotErr(w, err)
		return
	}
	resp := map[string]any{
		"ok":        true,
		"bot":       map[string]any{"id": out.Bot.ID, "handle": out.Bot.Handle, "name": out.Bot.Name, "label": out.Bot.Label},
		"delivered": out.Delivered, "duplicate": out.Duplicate,
	}
	if out.TaskID != "" {
		resp["task_id"] = out.TaskID
	}
	if out.TaskErr != "" {
		resp["task_error"] = out.TaskErr
	}
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/node/bots/list
func (s *server) handleNodeBotList(w http.ResponseWriter, r *http.Request, c botCaller) {
	list, err := s.orch.ListBotsFor(r.Context(), c.node.UserID, c.task)
	if err != nil {
		nodeBotErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bots": list, "templates": templates.AgentCatalog()})
}
