package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/nexus/engine/internal/contracts"
)

// NOWPaymentsOptions configures the NOWPayments (crypto) provider.
type NOWPaymentsOptions struct {
	APIKey    string // dashboard API key (x-api-key)
	IPNSecret string // IPN secret key used to sign callbacks
	Sandbox   bool   // use api-sandbox.nowpayments.io
	// BaseURL overrides the API base (tests).
	BaseURL string
}

// NOWPayments creates hosted crypto invoices priced in USD and verifies IPN
// callbacks (x-nowpayments-sig = hex(HMAC-SHA512(secret, sorted JSON body))).
type NOWPayments struct {
	cfg Config
	opt NOWPaymentsOptions
}

// NewNOWPayments returns a NOWPayments provider.
func NewNOWPayments(cfg Config, opt NOWPaymentsOptions) *NOWPayments {
	if opt.BaseURL == "" {
		opt.BaseURL = "https://api.nowpayments.io/v1"
		if opt.Sandbox {
			opt.BaseURL = "https://api-sandbox.nowpayments.io/v1"
		}
	}
	return &NOWPayments{cfg: cfg, opt: opt}
}

func (p *NOWPayments) Name() string     { return "nowpayments" }
func (p *NOWPayments) Currency() string { return "USD" }

func (p *NOWPayments) PriceMinor(priceMicroUSD int64) (int64, error) {
	return usdToMinor(priceMicroUSD, 1)
}

type nowInvoiceReq struct {
	PriceAmount      float64 `json:"price_amount"`
	PriceCurrency    string  `json:"price_currency"`
	OrderID          string  `json:"order_id"`
	OrderDescription string  `json:"order_description"`
	IPNCallbackURL   string  `json:"ipn_callback_url"`
	SuccessURL       string  `json:"success_url"`
	CancelURL        string  `json:"cancel_url"`
	IsFixedRate      bool    `json:"is_fixed_rate"`
	IsFeePaidByUser  bool    `json:"is_fee_paid_by_user"`
}

// CreateCheckout creates an invoice whose order_id is our order id.
func (p *NOWPayments) CreateCheckout(ctx context.Context, o contracts.PaymentOrder, description string) (Checkout, error) {
	if strings.ToUpper(o.Currency) != "USD" {
		return Checkout{}, fmt.Errorf("nowpayments: order currency %s != USD", o.Currency)
	}
	body, _ := json.Marshal(nowInvoiceReq{
		PriceAmount:      float64(o.PriceMinor) / 100,
		PriceCurrency:    "usd",
		OrderID:          o.ID,
		OrderDescription: description,
		IPNCallbackURL:   p.cfg.WebhookURL(p.Name()),
		SuccessURL:       p.cfg.ReturnURL(o.ID),
		CancelURL:        p.cfg.ReturnURL(o.ID),
		IsFixedRate:      true,
		IsFeePaidByUser:  false,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.opt.BaseURL+"/invoice", bytes.NewReader(body))
	if err != nil {
		return Checkout{}, err
	}
	req.Header.Set("x-api-key", p.opt.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.cfg.client().Do(req)
	if err != nil {
		return Checkout{}, fmt.Errorf("nowpayments: create invoice: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return Checkout{}, fmt.Errorf("nowpayments: create invoice: HTTP %d: %s", resp.StatusCode, truncate(raw, 300))
	}
	var out struct {
		ID         json.Number `json:"id"`
		InvoiceURL string      `json:"invoice_url"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil || out.ID == "" || out.InvoiceURL == "" {
		// id may arrive as a JSON string; retry loosely.
		var alt struct {
			ID         string `json:"id"`
			InvoiceURL string `json:"invoice_url"`
		}
		if json.Unmarshal(raw, &alt) != nil || alt.ID == "" || alt.InvoiceURL == "" {
			return Checkout{}, fmt.Errorf("nowpayments: unexpected invoice response: %s", truncate(raw, 300))
		}
		return Checkout{ProviderRef: alt.ID, URL: alt.InvoiceURL}, nil
	}
	return Checkout{ProviderRef: out.ID.String(), URL: out.InvoiceURL}, nil
}

// sortedJSON re-encodes a JSON document with object keys sorted at every
// level, no insignificant whitespace, no HTML escaping and number literals
// preserved — the canonical form NOWPayments signs.
func sortedJSON(body []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil { // encoding/json sorts map keys
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// IPNSignature returns the expected x-nowpayments-sig for body. Exported for
// tests and tooling.
func IPNSignature(secret string, body []byte) (string, error) {
	canon, err := sortedJSON(body)
	if err != nil {
		return "", err
	}
	m := hmac.New(sha512.New, []byte(secret))
	m.Write(canon)
	return fmt.Sprintf("%x", m.Sum(nil)), nil
}

type nowIPN struct {
	PaymentID     json.Number `json:"payment_id"`
	InvoiceID     json.Number `json:"invoice_id"`
	PaymentStatus string      `json:"payment_status"`
	OrderID       string      `json:"order_id"`
	PriceAmount   json.Number `json:"price_amount"`
	PriceCurrency string      `json:"price_currency"`
}

// ParseWebhook verifies and decodes an IPN callback.
func (p *NOWPayments) ParseWebhook(h http.Header, body []byte) (Event, error) {
	canon, err := sortedJSON(body)
	if err != nil {
		return Event{}, fmt.Errorf("nowpayments: decode ipn: %w", err)
	}
	m := hmac.New(sha512.New, []byte(p.opt.IPNSecret))
	m.Write(canon)
	if !verifyHexHMAC(m.Sum(nil), h.Get("x-nowpayments-sig")) {
		return Event{}, ErrBadSignature
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var n nowIPN
	if err := dec.Decode(&n); err != nil {
		return Event{}, fmt.Errorf("nowpayments: decode ipn: %w", err)
	}
	ev := Event{
		Kind:        EventIgnore,
		OrderID:     n.OrderID,
		ProviderRef: n.InvoiceID.String(),
		PaymentID:   n.PaymentID.String(),
		Currency:    strings.ToUpper(n.PriceCurrency),
		Raw:         n.PaymentStatus,
	}
	if n.PriceAmount != "" {
		if f, err := strconv.ParseFloat(n.PriceAmount.String(), 64); err == nil && f > 0 {
			ev.AmountMinor = int64(math.Round(f * 100))
		}
	}
	switch strings.ToLower(n.PaymentStatus) {
	case "finished":
		ev.Kind = EventPaid
	case "failed", "refunded":
		ev.Kind = EventFailed
	case "expired":
		ev.Kind = EventExpired
	}
	return ev, nil
}
