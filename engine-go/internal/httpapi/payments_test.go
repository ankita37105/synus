package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nexus/engine/internal/contracts"
	"github.com/nexus/engine/internal/payments"
	"github.com/nexus/engine/internal/store"
)

const rzpWebhookSecret = "whsec_test"

// payHarness runs the real store and the real Razorpay provider against a
// fake Razorpay API.
type payHarness struct {
	h      http.Handler
	st     contracts.Store
	orders contracts.OrderStore
	uid    string
	links  int
}

func newPayHarness(t *testing.T) *payHarness {
	t.Helper()
	t.Setenv(devFreeCreditsEnv, "")
	st, err := store.New(t.TempDir(), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, err := st.CreateUser(context.Background(), "buyer@example.com", "x")
	if err != nil {
		t.Fatal(err)
	}
	ph := &payHarness{st: st, orders: st.(contracts.OrderStore), uid: u.ID}

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ph.links++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"plink_test1","short_url":"https://rzp.io/i/test1","status":"created"}`))
	}))
	t.Cleanup(api.Close)

	rzp := payments.NewRazorpay(payments.Config{PublicURL: "https://nexus.example.com"}, payments.RazorpayOptions{
		KeyID: "rzp_test_x", KeySecret: "s", WebhookSecret: rzpWebhookSecret,
		Currency: "INR", FXRate: 84, BaseURL: api.URL,
	})
	ph.h = New(Deps{Store: st, Gateway: &fakeGateway{}, TokenSecret: testSecret, Orders: ph.orders, Payments: []payments.Provider{rzp}})
	return ph
}

func (ph *payHarness) authed(method, path string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tokenFor(ph.uid))
	rec := httptest.NewRecorder()
	ph.h.ServeHTTP(rec, req)
	return rec
}

func (ph *payHarness) webhook(body, sig string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/billing/webhook/razorpay", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Razorpay-Signature", sig)
	rec := httptest.NewRecorder()
	ph.h.ServeHTTP(rec, req)
	return rec
}

func rzpSign(body string) string {
	m := hmac.New(sha256.New, []byte(rzpWebhookSecret))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}

func rzpPaidBody(orderID string, amount int64, currency string) string {
	return `{"entity":"event","event":"payment_link.paid","payload":{"payment_link":{"entity":{"id":"plink_test1","reference_id":"` +
		orderID + `","amount":` + itoa(amount) + `,"amount_paid":` + itoa(amount) + `,"currency":"` + currency +
		`","status":"paid"}},"payment":{"entity":{"id":"pay_1","amount":` + itoa(amount) + `,"currency":"` + currency + `","status":"captured"}}}}`
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (ph *payHarness) balance(t *testing.T) int64 {
	b, err := ph.st.CreditBalance(context.Background(), ph.uid)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (ph *payHarness) checkout(t *testing.T) map[string]any {
	t.Helper()
	rec := ph.authed("POST", "/api/billing/checkout", map[string]any{"product_id": "pack_plus", "gateway": "razorpay"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("checkout: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestPaymentFlowRazorpayEndToEnd(t *testing.T) {
	ph := newPayHarness(t)

	co := ph.checkout(t)
	orderID := co["order_id"].(string)
	// $20 at 84 INR/USD = 1680.00 INR = 168000 paise; credit is $22.
	if co["checkout_url"] != "https://rzp.io/i/test1" || int64(co["price_minor"].(float64)) != 168000 ||
		co["currency"] != "INR" || int64(co["credit_microusd"].(float64)) != 22_000_000 {
		t.Fatalf("unexpected checkout: %v", co)
	}
	if ph.balance(t) != 0 {
		t.Fatal("checkout credited before payment")
	}

	// Forged webhook: rejected, no credit.
	body := rzpPaidBody(orderID, 168000, "INR")
	if r := ph.webhook(body, strings.Repeat("ab", 32)); r.Code != http.StatusUnauthorized {
		t.Fatalf("forged webhook: %d", r.Code)
	}
	// Underpaid (validly signed): no credit.
	under := rzpPaidBody(orderID, 100, "INR")
	if r := ph.webhook(under, rzpSign(under)); r.Code != http.StatusOK || ph.balance(t) != 0 {
		t.Fatalf("underpaid: code %d balance %d", r.Code, ph.balance(t))
	}
	// Wrong currency: no credit.
	usd := rzpPaidBody(orderID, 168000, "USD")
	if r := ph.webhook(usd, rzpSign(usd)); r.Code != http.StatusOK || ph.balance(t) != 0 {
		t.Fatalf("wrong currency: code %d balance %d", r.Code, ph.balance(t))
	}

	// Genuine webhook credits once; replays are no-ops.
	for i := 0; i < 3; i++ {
		if r := ph.webhook(body, rzpSign(body)); r.Code != http.StatusOK {
			t.Fatalf("webhook #%d: %d %s", i, r.Code, r.Body.String())
		}
	}
	if got := ph.balance(t); got != 22_000_000 {
		t.Fatalf("balance = %d want 22000000", got)
	}

	// Order visible to its owner as paid.
	rec := ph.authed("GET", "/api/billing/orders/"+orderID, nil)
	var ov map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	if rec.Code != http.StatusOK || ov["status"] != "paid" || ov["checkout_url"] != nil {
		t.Fatalf("order view: %d %v", rec.Code, ov)
	}
	if rec := ph.authed("GET", "/api/billing/orders", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), orderID) {
		t.Fatalf("list orders: %d %s", rec.Code, rec.Body.String())
	}

	// A later "expired" must not un-pay the order.
	exp := `{"event":"payment_link.expired","payload":{"payment_link":{"entity":{"id":"plink_test1","reference_id":"` + orderID + `"}}}}`
	ph.webhook(exp, rzpSign(exp))
	if o, _ := ph.orders.OrderByID(context.Background(), orderID); o.Status != contracts.OrderPaid {
		t.Fatalf("status after expired = %s", o.Status)
	}
}

func TestPaymentOrderNotVisibleToOtherUser(t *testing.T) {
	ph := newPayHarness(t)
	orderID := ph.checkout(t)["order_id"].(string)
	req := httptest.NewRequest("GET", "/api/billing/orders/"+orderID, nil)
	req.Header.Set("Authorization", "Bearer "+tokenFor("someone_else"))
	rec := httptest.NewRecorder()
	ph.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other user's order: %d", rec.Code)
	}
}

func TestPaymentWebhookUnknownProviderAndOrder(t *testing.T) {
	ph := newPayHarness(t)
	req := httptest.NewRequest("POST", "/api/billing/webhook/nowpayments", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	ph.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unconfigured provider webhook: %d", rec.Code)
	}
	body := rzpPaidBody("ord_doesnotexist", 168000, "INR")
	if r := ph.webhook(body, rzpSign(body)); r.Code != http.StatusOK || ph.balance(t) != 0 {
		t.Fatalf("unknown order: %d", r.Code)
	}
}

func TestGatewaysEndpoint(t *testing.T) {
	ph := newPayHarness(t)
	rec := ph.authed("GET", "/api/billing/gateways", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"razorpay","enabled":true,"currency":"INR"`) ||
		!strings.Contains(rec.Body.String(), `"id":"nowpayments","enabled":false`) {
		t.Fatalf("gateways: %d %s", rec.Code, rec.Body.String())
	}
	// Unconfigured gateway checkout is refused without minting.
	if r := ph.authed("POST", "/api/billing/checkout", map[string]any{"product_id": "pack_plus", "gateway": "nowpayments"}); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured checkout: %d", r.Code)
	}
}
