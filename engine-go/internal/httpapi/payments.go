package httpapi

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
	"github.com/nexus/engine/internal/payments"
	"github.com/nexus/engine/internal/store"
)

// product is a server-side priced catalogue entry. Price is what the buyer
// pays (USD); Credit is the micro-USD balance granted when the order settles.
// Mirrors web-panel/src/routes/dashboard/billing/catalog.ts, which is display
// only. Passes are one-time purchases for now (no recurring billing).
type product struct {
	PriceMicroUSD  int64
	CreditMicroUSD int64
	Name           string
}

var products = map[string]product{
	"pack_starter": {5_000_000, 5_000_000, "Nexus Starter credit pack"},
	"pack_plus":    {20_000_000, 22_000_000, "Nexus Plus credit pack"},
	"pack_pro":     {50_000_000, 57_500_000, "Nexus Pro credit pack"},
	"pass_lite":    {10_000_000, 11_000_000, "Nexus Lite pass"},
	"pass_studio":  {40_000_000, 48_000_000, "Nexus Studio pass"},
}

// Custom top-up bounds (amount_microusd without a product_id).
const (
	minCustomMicroUSD int64 = 1_000_000     // $1
	maxCustomMicroUSD int64 = 1_000_000_000 // $1000
)

// Checkout throttle per user: each checkout creates a provider-side object.
const (
	checkoutMaxPerWindow = 20
	checkoutWindow       = time.Hour
)

// webhookBodyLimit bounds webhook payloads (provider payloads are a few KB).
const webhookBodyLimit = 256 << 10

func (s *server) provider(name string) payments.Provider {
	for _, p := range s.deps.Payments {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// ---- views ----

type orderView struct {
	ID             string `json:"id"`
	Gateway        string `json:"gateway"`
	ProductID      string `json:"product_id"`
	Status         string `json:"status"`
	CreditMicroUSD int64  `json:"credit_microusd"`
	PriceMinor     int64  `json:"price_minor"`
	Currency       string `json:"currency"`
	CheckoutURL    string `json:"checkout_url,omitempty"`
	CreatedAt      int64  `json:"created_at"`
	PaidAt         int64  `json:"paid_at,omitempty"`
}

func toOrderView(o contracts.PaymentOrder) orderView {
	v := orderView{
		ID: o.ID, Gateway: o.Provider, ProductID: o.ProductID, Status: o.Status,
		CreditMicroUSD: o.CreditMicroUSD, PriceMinor: o.PriceMinor, Currency: o.Currency,
		CreatedAt: o.CreatedAt.Unix(),
	}
	if o.Status == contracts.OrderPending {
		v.CheckoutURL = o.CheckoutURL // only useful while still payable
	}
	if !o.PaidAt.IsZero() {
		v.PaidAt = o.PaidAt.Unix()
	}
	return v
}

// ---- handlers ----

// handleGateways reports which payment gateways are configured.
func (s *server) handleGateways(w http.ResponseWriter, r *http.Request) {
	type gw struct {
		ID       string `json:"id"`
		Enabled  bool   `json:"enabled"`
		Currency string `json:"currency"`
	}
	out := []gw{}
	for _, name := range []string{"razorpay", "nowpayments"} {
		g := gw{ID: name, Currency: map[string]string{"razorpay": "INR", "nowpayments": "USD"}[name]}
		if p := s.provider(name); p != nil && s.deps.Orders != nil {
			g.Enabled = true
			g.Currency = p.Currency()
		}
		out = append(out, g)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"gateways":         out,
		"dev_free_credits": devFreeCreditsEnabled(),
	})
}

// handleCheckout starts a purchase.
//
// With the requested gateway configured, it creates a pending order (price
// and credit fixed server-side), creates the provider's hosted checkout and
// returns its URL. It NEVER grants credit: only a verified webhook does.
//
// With the gateway not configured, NX_DEV_FREE_CREDITS=1 grants the credit
// immediately (capped) for local development; otherwise 503.
func (s *server) handleCheckout(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in checkoutRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	in.ProductID = strings.TrimSpace(in.ProductID)
	in.Gateway = strings.ToLower(strings.TrimSpace(in.Gateway))

	var p product
	if pr, ok := products[in.ProductID]; ok {
		p = pr
	} else if in.ProductID == "" && in.AmountMicroUSD > 0 {
		if in.AmountMicroUSD < minCustomMicroUSD || in.AmountMicroUSD > maxCustomMicroUSD {
			writeErr(w, http.StatusBadRequest, "amount_microusd must be between $1 and $1000")
			return
		}
		p = product{in.AmountMicroUSD, in.AmountMicroUSD, "Nexus credit top-up"}
	} else {
		writeErr(w, http.StatusBadRequest, "unknown product_id and no amount_microusd")
		return
	}

	if in.Gateway == "" {
		in.Gateway = "razorpay"
	}
	if in.Gateway != "razorpay" && in.Gateway != "nowpayments" {
		writeErr(w, http.StatusBadRequest, "unknown gateway (use razorpay or nowpayments)")
		return
	}
	prov := s.provider(in.Gateway)
	if prov == nil || s.deps.Orders == nil {
		if devFreeCreditsEnabled() {
			s.devGrant(w, r, userID, in.Gateway, in.ProductID, p.CreditMicroUSD)
			return
		}
		writeErr(w, http.StatusServiceUnavailable, "payment gateway "+in.Gateway+" is not configured")
		return
	}

	if !s.checkoutLimiter.allow("checkout:" + userID) {
		writeErr(w, http.StatusTooManyRequests, "too many checkouts; try again later")
		return
	}

	price, err := prov.PriceMinor(p.PriceMicroUSD)
	if err != nil {
		log.Printf("httpapi: checkout price: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not price order")
		return
	}
	order := contracts.PaymentOrder{
		ID:             randomID("ord"),
		UserID:         userID,
		Provider:       prov.Name(),
		ProductID:      in.ProductID,
		CreditMicroUSD: p.CreditMicroUSD,
		PriceMinor:     price,
		Currency:       prov.Currency(),
		Status:         contracts.OrderPending,
	}
	// Persist first, so a webhook can always find the order.
	if err := s.deps.Orders.CreateOrder(r.Context(), order); err != nil {
		log.Printf("httpapi: create order: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not create order")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer cancel()
	co, err := prov.CreateCheckout(ctx, order, p.Name)
	if err != nil {
		log.Printf("httpapi: %s checkout for %s: %v", prov.Name(), order.ID, err)
		_ = s.deps.Orders.MarkOrder(ctx, order.ID, contracts.OrderFailed)
		writeErr(w, http.StatusBadGateway, "payment provider error; try again")
		return
	}
	if err := s.deps.Orders.SetOrderCheckout(ctx, order.ID, co.ProviderRef, co.URL); err != nil {
		log.Printf("httpapi: save checkout for %s: %v", order.ID, err)
		_ = s.deps.Orders.MarkOrder(ctx, order.ID, contracts.OrderFailed)
		writeErr(w, http.StatusInternalServerError, "could not save checkout")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"order_id":        order.ID,
		"gateway":         order.Provider,
		"status":          order.Status,
		"checkout_url":    co.URL,
		"credit_microusd": order.CreditMicroUSD,
		"price_minor":     order.PriceMinor,
		"currency":        order.Currency,
		"product_id":      order.ProductID,
	})
}

// devGrant is the NX_DEV_FREE_CREDITS path: immediate, capped, unpaid credit.
func (s *server) devGrant(w http.ResponseWriter, r *http.Request, userID, gateway, productID string, grant int64) {
	if grant > devFreeCreditCapMicroUSD {
		grant = devFreeCreditCapMicroUSD
	}
	if err := s.deps.Store.AddCredit(r.Context(), userID, grant); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not credit account")
		return
	}
	balance, err := s.deps.Store.CreditBalance(r.Context(), userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "credited, but balance read failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order_id":          randomID("ord"),
		"gateway":           gateway,
		"status":            "completed",
		"granted_microusd":  grant,
		"balance_microusd":  balance,
		"balance_usd":       float64(balance) / 1_000_000,
		"product_id":        productID,
		"verification_note": "dev free credits (" + devFreeCreditsEnv + "=1): no payment taken",
	})
}

func (s *server) handleListOrders(w http.ResponseWriter, r *http.Request) {
	if s.deps.Orders == nil {
		writeJSON(w, http.StatusOK, map[string]any{"orders": []orderView{}})
		return
	}
	list, err := s.deps.Orders.ListOrders(r.Context(), userIDFrom(r.Context()), 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not list orders")
		return
	}
	out := make([]orderView, 0, len(list))
	for _, o := range list {
		out = append(out, toOrderView(o))
	}
	writeJSON(w, http.StatusOK, map[string]any{"orders": out})
}

func (s *server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	if s.deps.Orders == nil {
		writeErr(w, http.StatusNotFound, "order not found")
		return
	}
	o, err := s.deps.Orders.OrderByID(r.Context(), r.PathValue("id"))
	// Another user's order is indistinguishable from a missing one.
	if err != nil || o.UserID != userIDFrom(r.Context()) {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusInternalServerError, "could not read order")
			return
		}
		writeErr(w, http.StatusNotFound, "order not found")
		return
	}
	writeJSON(w, http.StatusOK, toOrderView(o))
}

// handleWebhook receives provider notifications. It is unauthenticated: the
// provider signature over the raw body is the only trust anchor. Return codes
// drive provider retries: 2xx = done, 5xx = retry later.
func (s *server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	prov := s.provider(name)
	if prov == nil || s.deps.Orders == nil {
		writeErr(w, http.StatusNotFound, "unknown payment provider")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookBodyLimit))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "could not read body")
		return
	}
	ev, err := prov.ParseWebhook(r.Header, body)
	if errors.Is(err, payments.ErrBadSignature) {
		log.Printf("httpapi: %s webhook: bad signature from %s", name, clientIP(r))
		writeErr(w, http.StatusUnauthorized, "invalid signature")
		return
	}
	if err != nil {
		log.Printf("httpapi: %s webhook: %v", name, err)
		writeErr(w, http.StatusBadRequest, "malformed payload")
		return
	}
	if ev.Kind == payments.EventIgnore {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": ev.Raw})
		return
	}

	ctx := context.WithoutCancel(r.Context())
	order, err := s.findOrder(ctx, name, ev)
	if errors.Is(err, store.ErrNotFound) {
		// Not ours (e.g. a link created outside Nexus). Ack so it isn't retried.
		log.Printf("httpapi: %s webhook %s: no matching order (order=%q ref=%q)", name, ev.Raw, ev.OrderID, ev.ProviderRef)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": "unknown order"})
		return
	}
	if err != nil {
		log.Printf("httpapi: %s webhook: order lookup: %v", name, err)
		writeErr(w, http.StatusInternalServerError, "storage error")
		return
	}

	switch ev.Kind {
	case payments.EventPaid:
		if ev.Currency != order.Currency || ev.AmountMinor < order.PriceMinor {
			log.Printf("httpapi: %s webhook: REJECTED paid event for %s: got %d %s, order is %d %s",
				name, order.ID, ev.AmountMinor, ev.Currency, order.PriceMinor, order.Currency)
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "reason": "amount mismatch"})
			return
		}
		credited, err := s.deps.Orders.CompleteOrder(ctx, order.ID, ev.PaymentID)
		if err != nil {
			log.Printf("httpapi: %s webhook: complete %s: %v", name, order.ID, err)
			writeErr(w, http.StatusInternalServerError, "storage error")
			return
		}
		if credited {
			log.Printf("httpapi: order %s paid via %s: +%d micro-USD to %s", order.ID, name, order.CreditMicroUSD, order.UserID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "credited": credited})
	case payments.EventFailed, payments.EventExpired:
		status := contracts.OrderFailed
		if ev.Kind == payments.EventExpired {
			status = contracts.OrderExpired
		}
		if order.Status == contracts.OrderPaid {
			log.Printf("httpapi: %s webhook: %s on already-paid order %s (refund/chargeback?) — review manually", name, ev.Raw, order.ID)
		}
		if err := s.deps.Orders.MarkOrder(ctx, order.ID, status); err != nil {
			writeErr(w, http.StatusInternalServerError, "storage error")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// findOrder resolves the event to a stored order of this provider, checking
// that our order id and the provider ref (when both are known) agree.
func (s *server) findOrder(ctx context.Context, provider string, ev payments.Event) (contracts.PaymentOrder, error) {
	var (
		o   contracts.PaymentOrder
		err error
	)
	if ev.OrderID != "" {
		o, err = s.deps.Orders.OrderByID(ctx, ev.OrderID)
	} else {
		o, err = s.deps.Orders.OrderByProviderRef(ctx, provider, ev.ProviderRef)
	}
	if err != nil {
		return o, err
	}
	if o.Provider != provider {
		return contracts.PaymentOrder{}, store.ErrNotFound
	}
	if ev.ProviderRef != "" && o.ProviderRef != "" && ev.ProviderRef != o.ProviderRef {
		return contracts.PaymentOrder{}, store.ErrNotFound
	}
	return o, nil
}
