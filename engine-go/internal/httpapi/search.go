package httpapi

// search.go: GET /api/search/messages?q=&limit= — message search for the command palette.
// Only the caller's own threads are searched (the store is keyed by the token's user).

import (
	"context"
	"errors"
	"strings"
	"net/http"
	"strconv"
	"sync"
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
	searchInFlightMu sync.Mutex
	searchInFlight   = map[string]int{} // userID -> running searches (entry removed at 0)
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
	searchInFlightMu.Lock()
	defer searchInFlightMu.Unlock()
	if searchInFlight[userID] >= searchMaxInFlight {
		return nil, false
	}
	searchInFlight[userID]++
	var once sync.Once
	return func() {
		once.Do(func() {
			searchInFlightMu.Lock()
			defer searchInFlightMu.Unlock()
			if searchInFlight[userID]--; searchInFlight[userID] <= 0 {
				delete(searchInFlight, userID)
			}
		})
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
	// In-flight cap first: a request it rejects must not spend a rate-limit token.
	release, ok := acquireSearch(uid)
	if !ok {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", searchBusyMsg)
		return
	}
	defer release()
	if !s.searchLimiter().Allow("user:" + uid) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", searchBusyMsg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	hits, err := ss.SearchMessages(ctx, uid, q, limit)
	if err != nil {
		if searchTimedOut(err) {
			w.Header().Set("Retry-After", "2")
			writeErrCode(w, http.StatusServiceUnavailable, "search_busy", "Search is taking too long right now, try again in a moment.")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not search messages")
		return
	}
	if hits == nil {
		hits = []contracts.MessageHit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": hits})
}

// searchTimedOut reports a context deadline/cancel or a Postgres statement
// timeout (SQLSTATE 57014, query_canceled).
func searchTimedOut(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var coder interface{ SQLState() string }
	if errors.As(err, &coder) && coder.SQLState() == "57014" {
		return true
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "statement timeout") || strings.Contains(m, "sqlstate 57014")
}
