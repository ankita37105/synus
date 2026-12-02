package httpapi

// search.go: GET /api/search/messages?q=&limit= — message search for the command palette.
// Only the caller's own threads are searched (the store is keyed by the token's user).

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synus/hub/internal/contracts"
)

const (
	searchMax         = 30 // requests per user per minute
	searchMaxInFlight = 2  // concurrent searches per user
	searchBusyMsg     = "Search is busy, try again in a moment."
)

var (
	searchLimiters sync.Map // *server -> Limiter
	searchInFlight sync.Map // userID -> *atomic.Int32
)

func (s *server) searchLimiter() Limiter {
	if l, ok := searchLimiters.Load(s); ok {
		return l.(Limiter)
	}
	var l Limiter
	if s.deps.NewLimiter != nil {
		l = s.deps.NewLimiter("search_messages", searchMax, time.Minute)
	}
	if l == nil {
		l = newRateLimiter(searchMax, time.Minute, loginMaxKeys)
	}
	got, _ := searchLimiters.LoadOrStore(s, l)
	return got.(Limiter)
}

// acquireSearch takes one in-flight slot for the user; the returned func releases it.
func acquireSearch(userID string) (func(), bool) {
	v, _ := searchInFlight.LoadOrStore(userID, new(atomic.Int32))
	c := v.(*atomic.Int32)
	if c.Add(1) > searchMaxInFlight {
		c.Add(-1)
		return nil, false
	}
	return func() {
		if c.Add(-1) == 0 {
			searchInFlight.CompareAndDelete(userID, v)
		}
	}, true
}

func (s *server) registerSearch(mux *http.ServeMux) {
	mux.Handle("GET /api/search/messages", s.auth(http.HandlerFunc(s.handleSearchMessages)))
}

func (s *server) handleSearchMessages(w http.ResponseWriter, r *http.Request) {
	ss, ok := s.deps.Store.(contracts.MessageSearchStore)
	if !ok {
		writeErrCode(w, http.StatusNotImplemented, "not_implemented", "message search is not supported by this store")
		return
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive number")
			return
		}
		limit = n
	}
	uid := userIDFrom(r.Context())
	q := r.URL.Query().Get("q")
	if len(contracts.SearchTerms(q)) == 0 { // nothing worth searching: no store work, no quota
		writeJSON(w, http.StatusOK, map[string]any{"results": []contracts.MessageHit{}})
		return
	}
	if !s.searchLimiter().Allow("user:" + uid) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", searchBusyMsg)
		return
	}
	release, ok := acquireSearch(uid)
	if !ok {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", searchBusyMsg)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	hits, err := ss.SearchMessages(ctx, uid, q, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not search messages")
		return
	}
	if hits == nil {
		hits = []contracts.MessageHit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": hits})
}
