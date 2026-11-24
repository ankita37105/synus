package httpapi

import (
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
)

// ---- GET /api/me ----

func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	u, err := s.deps.Store.UserByID(r.Context(), userID)
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "account no longer exists")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load account")
		return
	}
	prof, err := s.deps.Store.GetAgentProfile(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load agent profile")
		return
	}
	hasModel, err := s.deps.Store.HasAckedModel(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load onboarding state")
		return
	}
	hasNode, err := s.deps.Store.HasRegisteredNode(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load onboarding state")
		return
	}
	isAdmin := false
	if s.acct != nil {
		if isAdmin, err = s.isAdmin(r.Context(), userID); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load account")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":     toUserView(u),
		"is_admin": isAdmin,
		// bots_enabled: the hub serves /api/bots (Phase 1); the web shows the
		// bot sidebar when true.
		"bots_enabled": s.botsEnabled(),
		"onboarding": map[string]bool{
			// has_model: a model secret acked on >=1 node. has_node: any node
			// that ever registered (online or not).
			"has_model":      hasModel,
			"has_node":       hasNode,
			"has_agent_name": prof.Exists && strings.TrimSpace(prof.Name) != "",
		},
	})
}

// ---- GET/PUT /api/agent ----

const (
	maxAgentNameLen = 40
	defaultShape    = "orb"
	defaultColor    = "#2f7bff"
)

var (
	colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	validShapes  = map[string]bool{"orb": true, "square": true, "blob": true, "spark": true}
)

type avatarView struct {
	Shape string `json:"shape"`
	Color string `json:"color"`
}

type agentView struct {
	Name   string     `json:"name"`
	Avatar avatarView `json:"avatar"`
}

func toAgentView(p contracts.AgentProfile) agentView {
	v := agentView{Name: p.Name, Avatar: avatarView{Shape: p.Shape, Color: p.Color}}
	if v.Avatar.Shape == "" {
		v.Avatar.Shape = defaultShape
	}
	if v.Avatar.Color == "" {
		v.Avatar.Color = defaultColor
	}
	return v
}

func (s *server) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	prof, err := s.deps.Store.GetAgentProfile(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load agent profile")
		return
	}
	// With bots the store answers from the default bot (compatibility view);
	// its shape may be one the old view lacks and its colour a palette index.
	v := toAgentView(prof)
	if !validShapes[v.Avatar.Shape] {
		v.Avatar.Shape = defaultShape
	}
	if !colorPattern.MatchString(v.Avatar.Color) {
		v.Avatar.Color = defaultColor
	}
	writeJSON(w, http.StatusOK, v)
}

type putAgentRequest struct {
	Name   string      `json:"name"`
	Avatar *avatarView `json:"avatar"`
}

func (s *server) handlePutAgent(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in putAgentRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxAgentNameLen {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "agent name must be 1-40 characters")
		return
	}
	cur, err := s.deps.Store.GetAgentProfile(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load agent profile")
		return
	}
	next := toAgentView(cur)
	bs, haveBots := s.botStore()
	var def contracts.Bot
	if haveBots {
		if def, err = bs.DefaultBot(r.Context(), userID); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load agent profile")
			return
		}
		next.Avatar = legacyAvatar(def.Avatar)
	}
	next.Name = name
	if in.Avatar != nil {
		if !validShapes[in.Avatar.Shape] {
			writeErrCode(w, http.StatusBadRequest, "invalid_avatar", "avatar.shape must be one of orb, square, blob, spark")
			return
		}
		if !colorPattern.MatchString(in.Avatar.Color) {
			writeErrCode(w, http.StatusBadRequest, "invalid_avatar", "avatar.color must be #rrggbb")
			return
		}
		next.Avatar = avatarView{Shape: in.Avatar.Shape, Color: strings.ToLower(in.Avatar.Color)}
	}
	p := contracts.AgentProfile{Name: next.Name, Shape: next.Avatar.Shape, Color: next.Avatar.Color}
	if err := s.deps.Store.SaveAgentProfile(r.Context(), userID, p); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save agent profile")
		return
	}
	if haveBots {
		// Keep the default bot in step (idempotent if the store already did).
		// Without an avatar the bot keeps its own look (the store's profile
		// mirror would otherwise flatten a new-only shape to the legacy view).
		look := def.Avatar
		if in.Avatar != nil {
			look = contracts.BotAvatar{Shape: next.Avatar.Shape, Color: paletteIndex(next.Avatar.Color), LegacyColor: next.Avatar.Color}
		}
		patch := contracts.BotPatch{Name: &next.Name, Avatar: &look}
		b, err := bs.UpdateBot(r.Context(), userID, def.ID, patch)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not save agent profile")
			return
		}
		log.Printf("audit: bot updated user=%s bot=%s via=agent", userID, b.ID)
		s.emitBot(r.Context(), userID, b)
	}
	if s.deps.Link != nil {
		// The agent's name is part of what nodes are configured with.
		s.deps.Link.PushConfig(r.Context(), userID)
	}
	writeJSON(w, http.StatusOK, next)
}
