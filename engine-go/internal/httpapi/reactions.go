package httpapi

// reactions.go: PUT/DELETE /api/messages/{id}/reactions/{emoji}. The user's
// emoji reactions on messages; both calls are idempotent and answer with the
// message's full reaction list. Other tabs get a message_reaction event.

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func (s *server) registerReactions(mux *http.ServeMux) {
	mux.Handle("PUT /api/messages/{id}/reactions/{emoji}", s.auth(http.HandlerFunc(s.handleSetReaction(true))))
	mux.Handle("DELETE /api/messages/{id}/reactions/{emoji}", s.auth(http.HandlerFunc(s.handleSetReaction(false))))
}

const reactionMax = 60 // PUT/DELETE calls per user per minute

var reactionLimiters sync.Map // *server -> Limiter

func (s *server) reactionLimiter() Limiter {
	if l, ok := reactionLimiters.Load(s); ok {
		return l.(Limiter)
	}
	var l Limiter
	if s.deps.NewLimiter != nil {
		l = s.deps.NewLimiter("reaction", reactionMax, time.Minute)
	}
	if l == nil {
		l = newRateLimiter(reactionMax, time.Minute, loginMaxKeys)
	}
	got, _ := reactionLimiters.LoadOrStore(s, l)
	return got.(Limiter)
}

func (s *server) handleSetReaction(on bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		rs, ok := s.deps.Store.(contracts.ReactionStore)
		if !ok {
			writeErrCode(w, http.StatusNotImplemented, "not_implemented", "reactions are not supported by this store")
			return
		}
		ctx := r.Context()
		userID := userIDFrom(ctx)
		if !s.reactionLimiter().Allow("user:" + userID) {
			writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "That is a lot of reactions at once. Try again in a minute.")
			return
		}
		msgID, emoji := r.PathValue("id"), contracts.NormalizeReaction(r.PathValue("emoji"))
		threadID, err := rs.SetReaction(ctx, userID, msgID, emoji, on)
		switch {
		case errors.Is(err, contracts.ErrNotFound):
			writeErrCode(w, http.StatusNotFound, "not_found", "message not found")
			return
		case errors.Is(err, contracts.ErrReactionInvalid):
			writeErrCode(w, http.StatusBadRequest, "invalid_reaction", "use a single emoji (at most 12 different ones per message)")
			return
		case errors.Is(err, contracts.ErrReactionBusy):
			w.Header().Set("Retry-After", "1")
			writeErrCode(w, http.StatusServiceUnavailable, "busy", "Reactions are busy, try again in a moment.")
			return
		case err != nil:
			writeErr(w, http.StatusInternalServerError, "could not save the reaction")
			return
		}
		list, err := rs.MessageReactions(ctx, userID, msgID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load reactions")
			return
		}
		if list == nil {
			list = []contracts.Reaction{}
		}
		s.emitThread(ctx, userID, threadID, wire.KindReaction, map[string]any{
			"thread_id": threadID, "message_id": msgID, "reactions": list,
		})
		writeJSON(w, http.StatusOK, map[string]any{"message_id": msgID, "thread_id": threadID, "reactions": list})
	}
}
