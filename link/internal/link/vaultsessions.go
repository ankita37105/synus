package link

// vaultsessions.go: the link's side of saved-session health. Every few minutes it asks vaultd
// for the status of each saved session (pv_health) and tells the hub: pv.sessions (origin hash +
// status only) when something changed, and pv.refresh_request for expired sessions whose login
// may be refreshed in the background. The hub decides (rate limit, claims, owner server).

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

const (
	pvHealthEvery     = 5 * time.Minute
	pvHealthResend    = 30 * time.Minute
	pvRefreshAskEvery = 30 * time.Minute
)

func (h *Handler) pvHealthTick(now time.Time) {
	w := h.pv()
	w.mu.Lock()
	if now.Sub(w.lastHealth) < pvHealthEvery {
		w.mu.Unlock()
		return
	}
	w.lastHealth = now
	w.mu.Unlock()

	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	var out struct {
		Sessions map[string]any `json:"sessions"`
		Refresh  []struct {
			OriginBlind string `json:"origin_blind"`
			Origin      string `json:"origin"`
			Label       string `json:"label"`
		} `json:"refresh"`
	}
	if err := h.pvClient().Do(ctx, "pv_health", map[string]any{}, &out); err != nil {
		return
	}
	sum := sha256.Sum256(jsonBytes(out.Sessions))
	w.mu.Lock()
	changed := sum != w.lastSum || now.Sub(w.lastSent) >= pvHealthResend
	if changed {
		w.lastSum, w.lastSent = sum, now
	}
	if w.asked == nil {
		w.asked = map[string]time.Time{}
	}
	var ask []int
	for i, c := range out.Refresh {
		if t, ok := w.asked[c.OriginBlind]; ok && now.Sub(t) < pvRefreshAskEvery {
			continue
		}
		w.asked[c.OriginBlind] = now
		ask = append(ask, i)
	}
	w.mu.Unlock()
	if changed {
		h.send(TypePVSessions, out.Sessions)
	}
	for _, i := range ask {
		c := out.Refresh[i]
		h.send(TypePVRefreshRequest, map[string]any{"origin_blind": c.OriginBlind, "origin": c.Origin, "label": c.Label})
	}
}

func jsonBytes(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
