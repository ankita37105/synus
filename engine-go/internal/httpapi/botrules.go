package httpapi

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// Per-bot rules, connector access and the review log (Phase 4). Session auth;
// a bot that is not the caller's is 404.
//
//	GET  /api/bots/{id}/rules                  -> {rules, allow, block, reviewer, updated_at}
//	PUT  /api/bots/{id}/rules                  {rules, allow, block, reviewer} -> same shape
//	GET  /api/bots/{id}/connectors             -> {connectors: [{connector_id, name, label, type, account, status, access}]}
//	PUT  /api/bots/{id}/connectors/{cid}       {access: off|read|write} -> {connector_id, access}
//	GET  /api/bots/{id}/reviews?before=&limit= -> {reviews: [...], next_before}
//
// POST /api/node/review is in botrules_node.go.

func (s *server) registerBotRules(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/bots/{id}/rules", h(s.handleGetBotRules))
	mux.Handle("PUT /api/bots/{id}/rules", h(s.handlePutBotRules))
	mux.Handle("GET /api/bots/{id}/connectors", h(s.handleListBotConnectors))
	mux.Handle("PUT /api/bots/{id}/connectors/{cid}", h(s.handlePutBotConnector))
	mux.Handle("GET /api/bots/{id}/reviews", h(s.handleListBotReviews))
	mux.Handle("POST /api/node/review", http.HandlerFunc(s.handleNodeReview))
}

type botRulesView struct {
	Rules     string   `json:"rules"`
	Allow     []string `json:"allow"`
	Block     []string `json:"block"`
	Reviewer  string   `json:"reviewer"`
	UpdatedAt int64    `json:"updated_at"`
}

func toBotRulesView(r contracts.BotRules) botRulesView {
	v := botRulesView{Rules: r.Rules, Allow: r.Allow, Block: r.Block, Reviewer: r.Reviewer}
	if v.Allow == nil {
		v.Allow = []string{}
	}
	if v.Block == nil {
		v.Block = []string{}
	}
	if v.Reviewer == "" {
		v.Reviewer = contracts.ReviewerOff
	}
	if !r.UpdatedAt.IsZero() {
		v.UpdatedAt = r.UpdatedAt.UnixMilli()
	}
	return v
}

// needBotRules answers 501 when the store has no rules support and 404 when the
// bot is not the caller's.
func (s *server) needBotRules(w http.ResponseWriter, r *http.Request) (contracts.BotRuleStore, string, string, bool) {
	rs, ok := s.deps.Store.(contracts.BotRuleStore)
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "bot rules are not available on this hub")
		return nil, "", "", false
	}
	userID, botID := userIDFrom(r.Context()), r.PathValue("id")
	if bs, ok := s.botStore(); ok {
		if _, err := bs.GetBot(r.Context(), userID, botID); err != nil {
			s.botErr(w, err)
			return nil, "", "", false
		}
	}
	return rs, userID, botID, true
}

func (s *server) botRulesErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, contracts.ErrBotRulesInvalid):
		writeErrCode(w, http.StatusBadRequest, "invalid_rules", "those rules are out of bounds (too long, too many entries or an unknown mode)")
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "not_found", "bot not found")
	default:
		log.Printf("httpapi: bot rules: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not load the bot's rules")
	}
}

func (s *server) handleGetBotRules(w http.ResponseWriter, r *http.Request) {
	rs, userID, botID, ok := s.needBotRules(w, r)
	if !ok {
		return
	}
	got, err := rs.GetBotRules(r.Context(), userID, botID)
	if err != nil {
		s.botRulesErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toBotRulesView(got))
}

func (s *server) handlePutBotRules(w http.ResponseWriter, r *http.Request) {
	rs, userID, botID, ok := s.needBotRules(w, r)
	if !ok {
		return
	}
	var in struct {
		Rules    string   `json:"rules"`
		Allow    []string `json:"allow"`
		Block    []string `json:"block"`
		Reviewer string   `json:"reviewer"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !contracts.ValidReviewer(in.Reviewer) {
		writeErrCode(w, http.StatusBadRequest, "invalid_rules", "reviewer must be off, review or strict")
		return
	}
	saved, err := rs.SaveBotRules(r.Context(), contracts.BotRules{UserID: userID, BotID: botID, Rules: in.Rules,
		Allow: in.Allow, Block: in.Block, Reviewer: in.Reviewer})
	if err != nil {
		s.botRulesErr(w, err)
		return
	}
	s.pushBotDenyList(r.Context(), userID)
	s.pushGatewayBots(r.Context(), userID) // the bot's rules reach its chat apps too
	writeJSON(w, http.StatusOK, toBotRulesView(saved))
}

func (s *server) handleListBotConnectors(w http.ResponseWriter, r *http.Request) {
	rs, userID, botID, ok := s.needBotRules(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	if s.deps.Connectors != nil {
		list, err := s.deps.Connectors.List(r.Context(), userID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not list connectors")
			return
		}
		rows, err := rs.ListBotConnectors(r.Context(), userID, botID)
		if err != nil {
			s.botRulesErr(w, err)
			return
		}
		access := map[string]string{}
		for _, c := range rows {
			access[c.ConnectorID] = c.Access
		}
		for _, c := range list {
			if c.UserID != "" && c.UserID != userID {
				continue
			}
			a := access[c.ID]
			if !contracts.ValidConnAccess(a) {
				a = contracts.ConnWrite
			}
			name := c.Label
			if name == "" {
				name = c.Type
			}
			out = append(out, map[string]any{"connector_id": c.ID, "name": name, "label": c.Label, "type": c.Type,
				"account": c.Account, "status": c.Status, "access": a})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connectors": out})
}

func (s *server) handlePutBotConnector(w http.ResponseWriter, r *http.Request) {
	rs, userID, botID, ok := s.needBotRules(w, r)
	if !ok {
		return
	}
	cid := r.PathValue("cid")
	var in struct {
		Access string `json:"access"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !contracts.ValidConnAccess(in.Access) {
		writeErrCode(w, http.StatusBadRequest, "invalid_access", "access must be off, read or write")
		return
	}
	found := false
	if s.deps.Connectors != nil {
		list, err := s.deps.Connectors.List(r.Context(), userID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not list connectors")
			return
		}
		for _, c := range list {
			if c.ID == cid && (c.UserID == "" || c.UserID == userID) {
				found = true
			}
		}
	}
	if !found {
		writeErrCode(w, http.StatusNotFound, "not_found", "connector not found")
		return
	}
	if err := rs.SetBotConnector(r.Context(), contracts.BotConnector{UserID: userID, BotID: botID, ConnectorID: cid, Access: in.Access}); err != nil {
		s.botRulesErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"connector_id": cid, "access": in.Access})
}

func (s *server) handleListBotReviews(w http.ResponseWriter, r *http.Request) {
	rs, userID, botID, ok := s.needBotRules(w, r)
	if !ok {
		return
	}
	var before time.Time
	if v := r.URL.Query().Get("before"); v != "" {
		ms, err := strconv.ParseInt(v, 10, 64)
		if err != nil || ms < 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_before", "before must be a time in milliseconds")
			return
		}
		before = time.UnixMilli(ms)
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErrCode(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive number")
			return
		}
		limit = min(n, 200)
	}
	list, err := rs.ListReviews(r.Context(), userID, botID, before, limit)
	if err != nil {
		s.botRulesErr(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	var next any
	for _, e := range list {
		ms := e.CreatedAt.UnixMilli()
		out = append(out, map[string]any{"id": e.ID, "tool": e.Tool, "summary": e.Summary, "verdict": e.Verdict, "source": e.Source,
			"reason": e.Reason, "model": e.Model, "bypass": e.Bypass, "where": e.Where, "task_id": e.TaskID,
			"thread_id": e.ThreadID, "created_at": ms})
		next = ms
	}
	if len(list) < limit {
		next = nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"reviews": out, "next_before": next})
}
