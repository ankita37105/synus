// Package payments integrates hosted-checkout payment providers (Razorpay
// Payment Links and NOWPayments crypto invoices) for buying Nexus credit.
//
// Flow, identical for every provider:
//
//  1. POST /api/billing/checkout creates a pending order in control.db with a
//     server-side price and credit amount, then asks the provider for a hosted
//     checkout page (CreateCheckout) and returns its URL.
//  2. The buyer pays on the provider's page.
//  3. The provider calls our webhook. ParseWebhook verifies the HMAC signature
//     over the raw body and normalises the payload into an Event.
//  4. The HTTP layer checks the event against the stored order (provider,
//     currency, amount) and settles it with OrderStore.CompleteOrder, which is
//     idempotent, so retries and duplicates never double-credit.
//
// A provider is only enabled when all of its secrets are configured, so with
// no env vars set the whole feature is dormant.
package payments

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// ErrBadSignature is returned by ParseWebhook when the signature is missing
// or does not match.
var ErrBadSignature = errors.New("payments: invalid webhook signature")

// EventKind is the normalised meaning of a provider webhook.
type EventKind int

const (
	// EventIgnore is any notification that does not change an order
	// (intermediate statuses, unrelated event types).
	EventIgnore EventKind = iota
	EventPaid
	EventFailed
	EventExpired
)

func (k EventKind) String() string {
	switch k {
	case EventPaid:
		return "paid"
	case EventFailed:
		return "failed"
	case EventExpired:
		return "expired"
	default:
		return "ignore"
	}
}

// Event is a verified, provider-neutral webhook notification.
type Event struct {
	Kind        EventKind
	OrderID     string // our order id, when the provider echoes it back
	ProviderRef string // provider's checkout id (payment link / invoice)
	PaymentID   string // provider's payment id
	AmountMinor int64  // amount paid/priced, minor units of Currency
	Currency    string // upper-case ISO code
	Raw         string // provider event/status name, for logs
}

// Checkout is a hosted checkout page created for an order.
type Checkout struct {
	ProviderRef string
	URL         string
}

// Provider is one payment gateway.
type Provider interface {
	// Name is the stable slug used in URLs and the orders table.
	Name() string
	// Currency is the ISO code the buyer is charged in.
	Currency() string
	// PriceMinor converts a USD price (micro-USD) to the minor units of
	// Currency, rounding up.
	PriceMinor(priceMicroUSD int64) (int64, error)
	// CreateCheckout creates the hosted payment page for a pending order.
	CreateCheckout(ctx context.Context, o contracts.PaymentOrder, description string) (Checkout, error)
	// ParseWebhook verifies and decodes a webhook delivery.
	ParseWebhook(h http.Header, body []byte) (Event, error)
}

// Config is shared provider configuration.
type Config struct {
	// PublicURL is the externally reachable origin of nx-hub, e.g.
	// https://nexus.example.com. Used for webhook and return URLs.
	PublicURL string
	// HTTPClient talks to provider APIs. Defaults to a 15s-timeout client.
	HTTPClient *http.Client
}

func (c Config) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// ReturnURL is where the provider sends the buyer after paying.
func (c Config) ReturnURL(orderID string) string {
	return strings.TrimRight(c.PublicURL, "/") + "/dashboard/billing?order=" + orderID
}

// WebhookURL is the provider-specific webhook endpoint on nx-hub.
func (c Config) WebhookURL(provider string) string {
	return strings.TrimRight(c.PublicURL, "/") + "/api/billing/webhook/" + provider
}

// usdToMinor converts micro-USD to minor units at rate (currency units per
// 1 USD) for a 2-decimal currency, rounding up so we never undercharge.
func usdToMinor(priceMicroUSD int64, rate float64) (int64, error) {
	if priceMicroUSD <= 0 {
		return 0, fmt.Errorf("payments: price must be positive")
	}
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0, fmt.Errorf("payments: invalid FX rate %v", rate)
	}
	// micro-USD -> cents is /10_000. Round to 6 decimals before ceil so a
	// rate like 84.1 does not ceil 8410.000000001 up to 8411.
	v := float64(priceMicroUSD) * rate / 10_000
	v = math.Ceil(math.Round(v*1e6) / 1e6)
	if v < 1 || v > float64(math.MaxInt64/2) {
		return 0, fmt.Errorf("payments: converted price %v out of range", v)
	}
	return int64(v), nil
}

// FromEnv builds every provider whose configuration is complete. Providers
// with partial configuration are skipped and reported in warnings, so a typo
// never silently half-enables a gateway.
func FromEnv(httpClient *http.Client) (providers []Provider, warnings []string) {
	cfg := Config{PublicURL: strings.TrimSpace(os.Getenv("NX_PUBLIC_URL")), HTTPClient: httpClient}

	rzpKeys := []string{"NX_RAZORPAY_KEY_ID", "NX_RAZORPAY_KEY_SECRET", "NX_RAZORPAY_WEBHOOK_SECRET"}
	nowKeys := []string{"NX_NOWPAYMENTS_API_KEY", "NX_NOWPAYMENTS_IPN_SECRET"}

	if set, missing := envSet(rzpKeys); set > 0 {
		switch {
		case len(missing) > 0:
			warnings = append(warnings, "razorpay disabled: missing "+strings.Join(missing, ", "))
		case cfg.PublicURL == "":
			warnings = append(warnings, "razorpay disabled: NX_PUBLIC_URL is not set")
		default:
			cur := strings.ToUpper(strings.TrimSpace(os.Getenv("NX_RAZORPAY_CURRENCY")))
			if cur == "" {
				cur = "INR"
			}
			rate := 1.0
			if cur != "USD" {
				r, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("NX_RAZORPAY_FX_RATE")), 64)
				if err != nil || r <= 0 {
					warnings = append(warnings, "razorpay disabled: NX_RAZORPAY_FX_RATE (units of "+cur+" per 1 USD) is required when NX_RAZORPAY_CURRENCY is not USD")
					break
				}
				rate = r
			}
			providers = append(providers, NewRazorpay(cfg, RazorpayOptions{
				KeyID:         os.Getenv("NX_RAZORPAY_KEY_ID"),
				KeySecret:     os.Getenv("NX_RAZORPAY_KEY_SECRET"),
				WebhookSecret: os.Getenv("NX_RAZORPAY_WEBHOOK_SECRET"),
				Currency:      cur,
				FXRate:        rate,
			}))
		}
	}

	if set, missing := envSet(nowKeys); set > 0 {
		switch {
		case len(missing) > 0:
			warnings = append(warnings, "nowpayments disabled: missing "+strings.Join(missing, ", "))
		case cfg.PublicURL == "":
			warnings = append(warnings, "nowpayments disabled: NX_PUBLIC_URL is not set")
		default:
			providers = append(providers, NewNOWPayments(cfg, NOWPaymentsOptions{
				APIKey:    os.Getenv("NX_NOWPAYMENTS_API_KEY"),
				IPNSecret: os.Getenv("NX_NOWPAYMENTS_IPN_SECRET"),
				Sandbox:   os.Getenv("NX_NOWPAYMENTS_SANDBOX") == "1",
			}))
		}
	}
	return providers, warnings
}

func envSet(keys []string) (set int, missing []string) {
	for _, k := range keys {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			set++
		} else {
			missing = append(missing, k)
		}
	}
	return set, missing
}

// truncate caps a provider error body for logs.
func truncate(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
