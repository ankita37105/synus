package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// RazorpayOptions configures the Razorpay provider.
type RazorpayOptions struct {
	KeyID         string  // rzp_live_... / rzp_test_...
	KeySecret     string  // API key secret
	WebhookSecret string  // secret set on the dashboard webhook
	Currency      string  // charge currency, default INR
	FXRate        float64 // units of Currency per 1 USD (1 for USD)
	// BaseURL overrides https://api.razorpay.com/v1 (tests).
	BaseURL string
	// LinkTTL is how long a payment link stays payable (default 24h, min 16m).
	LinkTTL time.Duration
}

// Razorpay creates Payment Links (a hosted page: UPI, cards, net-banking) and
// verifies payment_link.* webhooks.
type Razorpay struct {
	cfg Config
	opt RazorpayOptions
}

// NewRazorpay returns a Razorpay provider.
func NewRazorpay(cfg Config, opt RazorpayOptions) *Razorpay {
	if opt.Currency == "" {
		opt.Currency = "INR"
	}
	opt.Currency = strings.ToUpper(opt.Currency)
	if opt.FXRate <= 0 {
		opt.FXRate = 1
	}
	if opt.BaseURL == "" {
		opt.BaseURL = "https://api.razorpay.com/v1"
	}
	if opt.LinkTTL < 16*time.Minute {
		opt.LinkTTL = 24 * time.Hour
	}
	return &Razorpay{cfg: cfg, opt: opt}
}

func (p *Razorpay) Name() string     { return "razorpay" }
func (p *Razorpay) Currency() string { return p.opt.Currency }

func (p *Razorpay) PriceMinor(priceMicroUSD int64) (int64, error) {
	return usdToMinor(priceMicroUSD, p.opt.FXRate)
}

type rzpLinkReq struct {
	Amount         int64             `json:"amount"`
	Currency       string            `json:"currency"`
	AcceptPartial  bool              `json:"accept_partial"`
	ReferenceID    string            `json:"reference_id"`
	Description    string            `json:"description"`
	ExpireBy       int64             `json:"expire_by"`
	ReminderEnable bool              `json:"reminder_enable"`
	Notes          map[string]string `json:"notes"`
	CallbackURL    string            `json:"callback_url"`
	CallbackMethod string            `json:"callback_method"`
}

type rzpLinkResp struct {
	ID       string `json:"id"`
	ShortURL string `json:"short_url"`
}

// CreateCheckout creates a Payment Link whose reference_id is our order id.
func (p *Razorpay) CreateCheckout(ctx context.Context, o contracts.PaymentOrder, description string) (Checkout, error) {
	if strings.ToUpper(o.Currency) != p.opt.Currency {
		return Checkout{}, fmt.Errorf("razorpay: order currency %s != %s", o.Currency, p.opt.Currency)
	}
	body, _ := json.Marshal(rzpLinkReq{
		Amount:         o.PriceMinor,
		Currency:       p.opt.Currency,
		AcceptPartial:  false,
		ReferenceID:    o.ID,
		Description:    description,
		ExpireBy:       time.Now().Add(p.opt.LinkTTL).Unix(),
		ReminderEnable: false,
		Notes:          map[string]string{"nexus_order_id": o.ID, "nexus_user_id": o.UserID},
		CallbackURL:    p.cfg.ReturnURL(o.ID),
		CallbackMethod: "get",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.opt.BaseURL+"/payment_links", bytes.NewReader(body))
	if err != nil {
		return Checkout{}, err
	}
	req.SetBasicAuth(p.opt.KeyID, p.opt.KeySecret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.cfg.client().Do(req)
	if err != nil {
		return Checkout{}, fmt.Errorf("razorpay: create payment link: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return Checkout{}, fmt.Errorf("razorpay: create payment link: HTTP %d: %s", resp.StatusCode, truncate(raw, 300))
	}
	var out rzpLinkResp
	if err := json.Unmarshal(raw, &out); err != nil || out.ID == "" || out.ShortURL == "" {
		return Checkout{}, fmt.Errorf("razorpay: unexpected payment link response: %s", truncate(raw, 300))
	}
	return Checkout{ProviderRef: out.ID, URL: out.ShortURL}, nil
}

type rzpWebhook struct {
	Event   string `json:"event"`
	Payload struct {
		PaymentLink struct {
			Entity struct {
				ID          string `json:"id"`
				ReferenceID string `json:"reference_id"`
				Amount      int64  `json:"amount"`
				AmountPaid  int64  `json:"amount_paid"`
				Currency    string `json:"currency"`
				Status      string `json:"status"`
			} `json:"entity"`
		} `json:"payment_link"`
		Payment struct {
			Entity struct {
				ID       string `json:"id"`
				Amount   int64  `json:"amount"`
				Currency string `json:"currency"`
				Status   string `json:"status"`
			} `json:"entity"`
		} `json:"payment"`
	} `json:"payload"`
}

// verifyHexHMAC checks a hex-encoded HMAC signature in constant time.
func verifyHexHMAC(mac []byte, sigHex string) bool {
	got, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(sigHex)))
	if err != nil || len(got) == 0 {
		return false
	}
	return hmac.Equal(got, mac)
}

// ParseWebhook verifies X-Razorpay-Signature = hex(HMAC-SHA256(secret, body)).
func (p *Razorpay) ParseWebhook(h http.Header, body []byte) (Event, error) {
	m := hmac.New(sha256.New, []byte(p.opt.WebhookSecret))
	m.Write(body)
	if !verifyHexHMAC(m.Sum(nil), h.Get("X-Razorpay-Signature")) {
		return Event{}, ErrBadSignature
	}
	var w rzpWebhook
	if err := json.Unmarshal(body, &w); err != nil {
		return Event{}, fmt.Errorf("razorpay: decode webhook: %w", err)
	}
	link := w.Payload.PaymentLink.Entity
	ev := Event{
		Kind:        EventIgnore,
		OrderID:     link.ReferenceID,
		ProviderRef: link.ID,
		PaymentID:   w.Payload.Payment.Entity.ID,
		Currency:    strings.ToUpper(link.Currency),
		Raw:         w.Event,
	}
	switch w.Event {
	case "payment_link.paid":
		ev.Kind = EventPaid
		ev.AmountMinor = link.AmountPaid
		if ev.AmountMinor == 0 && strings.EqualFold(w.Payload.Payment.Entity.Status, "captured") {
			ev.AmountMinor = w.Payload.Payment.Entity.Amount
		}
	case "payment_link.expired":
		ev.Kind = EventExpired
	case "payment_link.cancelled":
		ev.Kind = EventFailed
	}
	return ev, nil
}
