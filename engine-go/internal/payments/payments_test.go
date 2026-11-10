package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nexus/engine/internal/contracts"
)

func hmac256Hex(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func hmac512Hex(secret, s string) string {
	m := hmac.New(sha512.New, []byte(secret))
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))
}

type captured struct {
	method, path string
	header       http.Header
	user, pass   string
	hasAuth      bool
	body         []byte
}

func newServer(t *testing.T, status int, resp string) (*httptest.Server, *captured) {
	t.Helper()
	c := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.method, c.path, c.header = r.Method, r.URL.Path, r.Header.Clone()
		c.user, c.pass, c.hasAuth = r.BasicAuth()
		c.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

// ---------- Razorpay CreateCheckout ----------

func newRzp(base string) *Razorpay {
	return NewRazorpay(Config{PublicURL: "https://nx.example.com/"}, RazorpayOptions{
		KeyID: "rzp_test_id", KeySecret: "rzp_secret", WebhookSecret: "whsec",
		Currency: "inr", FXRate: 84, BaseURL: base,
	})
}

func TestRazorpayCreateCheckout(t *testing.T) {
	srv, c := newServer(t, 200, `{"id":"plink_123","short_url":"https://rzp.io/i/abc"}`)
	p := newRzp(srv.URL)
	if p.Name() != "razorpay" || p.Currency() != "INR" {
		t.Fatalf("name/currency = %s/%s", p.Name(), p.Currency())
	}
	co, err := p.CreateCheckout(context.Background(),
		contracts.PaymentOrder{ID: "ord_1", UserID: "u1", PriceMinor: 168000, Currency: "INR"}, "Credit")
	if err != nil {
		t.Fatal(err)
	}
	if co.ProviderRef != "plink_123" || co.URL != "https://rzp.io/i/abc" {
		t.Fatalf("checkout = %+v", co)
	}
	if c.method != http.MethodPost || c.path != "/payment_links" {
		t.Fatalf("request = %s %s", c.method, c.path)
	}
	if !c.hasAuth || c.user != "rzp_test_id" || c.pass != "rzp_secret" {
		t.Fatalf("basic auth = %v %q %q", c.hasAuth, c.user, c.pass)
	}
	var got map[string]any
	if err := json.Unmarshal(c.body, &got); err != nil {
		t.Fatal(err)
	}
	if got["amount"].(float64) != 168000 || got["currency"] != "INR" ||
		got["reference_id"] != "ord_1" || got["accept_partial"] != false ||
		got["callback_url"] != "https://nx.example.com/dashboard/billing?order=ord_1" ||
		got["description"] != "Credit" {
		t.Fatalf("body = %s", c.body)
	}
	if got["expire_by"].(float64) <= 0 {
		t.Fatalf("expire_by missing")
	}
}

func TestRazorpayCreateCheckoutErrors(t *testing.T) {
	order := contracts.PaymentOrder{ID: "o", PriceMinor: 100, Currency: "INR"}
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"non2xx":      {400, `{"error":"bad"}`},
		"500":         {500, `oops`},
		"malformed":   {200, `not json`},
		"missing id":  {200, `{"short_url":"x"}`},
		"missing url": {200, `{"id":"x"}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newServer(t, tc.status, tc.body)
			if _, err := newRzp(srv.URL).CreateCheckout(context.Background(), order, "d"); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	t.Run("currency mismatch", func(t *testing.T) {
		srv, c := newServer(t, 200, `{}`)
		_, err := newRzp(srv.URL).CreateCheckout(context.Background(),
			contracts.PaymentOrder{ID: "o", PriceMinor: 100, Currency: "USD"}, "d")
		if err == nil {
			t.Fatal("expected error")
		}
		if c.method != "" {
			t.Fatal("no request should be made on mismatch")
		}
	})
	t.Run("lowercase currency ok", func(t *testing.T) {
		srv, _ := newServer(t, 201, `{"id":"a","short_url":"b"}`)
		if _, err := newRzp(srv.URL).CreateCheckout(context.Background(),
			contracts.PaymentOrder{ID: "o", PriceMinor: 100, Currency: "inr"}, "d"); err != nil {
			t.Fatal(err)
		}
	})
}

// ---------- Razorpay ParseWebhook ----------

const rzpPaidBody = `{"event":"payment_link.paid","payload":{"payment_link":{"entity":{"id":"plink_1","reference_id":"ord_9","amount":168000,"amount_paid":168000,"currency":"inr","status":"paid"}},"payment":{"entity":{"id":"pay_77","amount":168000,"currency":"INR","status":"captured"}}}}`

func rzpHdr(sig string) http.Header {
	h := http.Header{}
	if sig != "" {
		h.Set("X-Razorpay-Signature", sig)
	}
	return h
}

func TestRazorpayWebhookSignature(t *testing.T) {
	p := newRzp("")
	body := []byte(rzpPaidBody)
	good := hmac256Hex("whsec", body)

	if _, err := p.ParseWebhook(rzpHdr(good), body); err != nil {
		t.Fatalf("valid sig rejected: %v", err)
	}
	if _, err := p.ParseWebhook(rzpHdr(strings.ToUpper(good)), body); err != nil {
		t.Fatalf("uppercase hex rejected: %v", err)
	}
	bad := map[string]http.Header{
		"wrong":    rzpHdr(hmac256Hex("other", body)),
		"missing":  rzpHdr(""),
		"non-hex":  rzpHdr("zzzz-not-hex"),
		"odd-hex":  rzpHdr(good[:len(good)-1]),
		"truncate": rzpHdr(good[:10]),
	}
	for name, h := range bad {
		if _, err := p.ParseWebhook(h, body); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: err = %v, want ErrBadSignature", name, err)
		}
	}
	tampered := []byte(strings.Replace(rzpPaidBody, "168000", "100", 1))
	if _, err := p.ParseWebhook(rzpHdr(good), tampered); !errors.Is(err, ErrBadSignature) {
		t.Errorf("tampered: err = %v", err)
	}
}

func TestRazorpayWebhookEvents(t *testing.T) {
	p := newRzp("")
	parse := func(body string) Event {
		t.Helper()
		ev, err := p.ParseWebhook(rzpHdr(hmac256Hex("whsec", []byte(body))), []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	ev := parse(rzpPaidBody)
	want := Event{Kind: EventPaid, OrderID: "ord_9", ProviderRef: "plink_1", PaymentID: "pay_77",
		AmountMinor: 168000, Currency: "INR", Raw: "payment_link.paid"}
	if ev != want {
		t.Fatalf("paid = %+v, want %+v", ev, want)
	}

	// amount_paid absent: fall back to captured payment amount.
	ev = parse(`{"event":"payment_link.paid","payload":{"payment_link":{"entity":{"id":"l","reference_id":"o","currency":"INR"}},"payment":{"entity":{"id":"p","amount":500,"status":"captured"}}}}`)
	if ev.Kind != EventPaid || ev.AmountMinor != 500 {
		t.Fatalf("fallback = %+v", ev)
	}
	// not captured: amount stays 0.
	ev = parse(`{"event":"payment_link.paid","payload":{"payment_link":{"entity":{"id":"l","reference_id":"o","currency":"INR"}},"payment":{"entity":{"id":"p","amount":500,"status":"authorized"}}}}`)
	if ev.Kind != EventPaid || ev.AmountMinor != 0 {
		t.Fatalf("uncaptured = %+v", ev)
	}

	ev = parse(`{"event":"payment_link.expired","payload":{"payment_link":{"entity":{"id":"l","reference_id":"o","currency":"inr"}}}}`)
	if ev.Kind != EventExpired || ev.OrderID != "o" || ev.Currency != "INR" {
		t.Fatalf("expired = %+v", ev)
	}
	ev = parse(`{"event":"payment_link.cancelled","payload":{"payment_link":{"entity":{"id":"l","reference_id":"o"}}}}`)
	if ev.Kind != EventFailed {
		t.Fatalf("cancelled = %+v", ev)
	}
	ev = parse(`{"event":"payment.captured","payload":{}}`)
	if ev.Kind != EventIgnore || ev.Raw != "payment.captured" {
		t.Fatalf("unrelated = %+v", ev)
	}

	// valid signature but invalid JSON -> decode error, not ErrBadSignature
	bad := "{nope"
	_, err := p.ParseWebhook(rzpHdr(hmac256Hex("whsec", []byte(bad))), []byte(bad))
	if err == nil || errors.Is(err, ErrBadSignature) {
		t.Fatalf("bad json err = %v", err)
	}
}

// ---------- NOWPayments CreateCheckout ----------

func newNow(base string) *NOWPayments {
	return NewNOWPayments(Config{PublicURL: "https://nx.example.com"}, NOWPaymentsOptions{
		APIKey: "np_key", IPNSecret: "ipn_secret", BaseURL: base,
	})
}

func TestNOWPaymentsCreateCheckout(t *testing.T) {
	for name, resp := range map[string]string{
		"numeric id": `{"id":5077125051,"invoice_url":"https://nowpayments.io/payment/?iid=5077125051"}`,
		"string id":  `{"id":"5077125051","invoice_url":"https://nowpayments.io/payment/?iid=5077125051"}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv, c := newServer(t, 200, resp)
			p := newNow(srv.URL)
			if p.Name() != "nowpayments" || p.Currency() != "USD" {
				t.Fatalf("name/currency = %s/%s", p.Name(), p.Currency())
			}
			co, err := p.CreateCheckout(context.Background(),
				contracts.PaymentOrder{ID: "ord_2", PriceMinor: 2050, Currency: "USD"}, "Credit")
			if err != nil {
				t.Fatal(err)
			}
			if co.ProviderRef != "5077125051" || co.URL != "https://nowpayments.io/payment/?iid=5077125051" {
				t.Fatalf("checkout = %+v", co)
			}
			if c.method != http.MethodPost || c.path != "/invoice" {
				t.Fatalf("request = %s %s", c.method, c.path)
			}
			if c.header.Get("x-api-key") != "np_key" {
				t.Fatalf("api key = %q", c.header.Get("x-api-key"))
			}
			var got map[string]any
			if err := json.Unmarshal(c.body, &got); err != nil {
				t.Fatal(err)
			}
			if got["price_amount"].(float64) != 20.5 || got["price_currency"] != "usd" ||
				got["order_id"] != "ord_2" ||
				got["ipn_callback_url"] != "https://nx.example.com/api/billing/webhook/nowpayments" {
				t.Fatalf("body = %s", c.body)
			}
		})
	}
}

func TestNOWPaymentsCreateCheckoutErrors(t *testing.T) {
	order := contracts.PaymentOrder{ID: "o", PriceMinor: 100, Currency: "USD"}
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"401":         {401, `{"message":"bad key"}`},
		"500":         {500, ``},
		"malformed":   {200, `<html>`},
		"missing url": {200, `{"id":1}`},
		"missing id":  {200, `{"invoice_url":"x"}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newServer(t, tc.status, tc.body)
			if _, err := newNow(srv.URL).CreateCheckout(context.Background(), order, "d"); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	t.Run("currency mismatch", func(t *testing.T) {
		srv, _ := newServer(t, 200, `{}`)
		if _, err := newNow(srv.URL).CreateCheckout(context.Background(),
			contracts.PaymentOrder{ID: "o", PriceMinor: 100, Currency: "INR"}, "d"); err == nil {
			t.Fatal("expected error")
		}
	})
}

// ---------- NOWPayments ParseWebhook ----------

func TestSortedJSONCanonicalForm(t *testing.T) {
	in := `{ "b" : { "d": 2.50, "c": "x/y" }, "a": 1 }`
	got, err := sortedJSON([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"a":1,"b":{"c":"x/y","d":2.50}}`
	if string(got) != want {
		t.Fatalf("canonical = %s, want %s", got, want)
	}
	// No HTML escaping.
	got, _ = sortedJSON([]byte(`{"z":"<a&b>","a":[3,{"y":1,"x":2}],"n":0.00012345,"t":20}`))
	const want2 = `{"a":[3,{"x":2,"y":1}],"n":0.00012345,"t":20,"z":"<a&b>"}`
	if string(got) != want2 {
		t.Fatalf("canonical2 = %s, want %s", got, want2)
	}
	// Signature computed independently over the hand-built string.
	sig, err := IPNSignature("sek", []byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if sig != hmac512Hex("sek", want) {
		t.Fatal("IPNSignature differs from independent HMAC")
	}
	if _, err := sortedJSON([]byte("{bad")); err == nil {
		t.Fatal("expected error for invalid json")
	}
}

func nowHdr(sig string) http.Header {
	h := http.Header{}
	if sig != "" {
		h.Set("x-nowpayments-sig", sig)
	}
	return h
}

// Keys deliberately unsorted, nested object, floats, "/" and "<" in strings.
const nowBody = `{"payment_id":5077125051,"payment_status":"finished","pay_address":"3EZ2uTdVDAMFXTfc6uLDDKR6o8qKBZXVkj","price_amount":20,"price_currency":"usd","pay_amount":0.00012345,"actually_paid":0.00012345,"pay_currency":"btc","order_id":"ord_5","order_description":"a/b <credit>","invoice_id":4522625843,"outcome":{"amount":19.5,"currency":"usdttrc20"},"created_at":"2024-01-01T00:00:00.000Z"}`

const nowCanon = `{"actually_paid":0.00012345,"created_at":"2024-01-01T00:00:00.000Z","invoice_id":4522625843,"order_description":"a/b <credit>","order_id":"ord_5","outcome":{"amount":19.5,"currency":"usdttrc20"},"pay_address":"3EZ2uTdVDAMFXTfc6uLDDKR6o8qKBZXVkj","pay_amount":0.00012345,"pay_currency":"btc","payment_id":5077125051,"payment_status":"finished","price_amount":20,"price_currency":"usd"}`

func TestNOWPaymentsWebhook(t *testing.T) {
	p := newNow("")
	sig := hmac512Hex("ipn_secret", nowCanon)
	ev, err := p.ParseWebhook(nowHdr(sig), []byte(nowBody))
	if err != nil {
		t.Fatalf("valid sig rejected: %v", err)
	}
	want := Event{Kind: EventPaid, OrderID: "ord_5", ProviderRef: "4522625843", PaymentID: "5077125051",
		AmountMinor: 2000, Currency: "USD", Raw: "finished"}
	if ev != want {
		t.Fatalf("event = %+v, want %+v", ev, want)
	}

	// Same document with different whitespace / key order still verifies.
	reordered := ` { "order_id":"ord_5", "payment_status":"finished", "price_currency":"usd", "price_amount":20,
	 "payment_id":5077125051, "invoice_id":4522625843, "pay_amount":0.00012345, "actually_paid":0.00012345,
	 "pay_currency":"btc","pay_address":"3EZ2uTdVDAMFXTfc6uLDDKR6o8qKBZXVkj","order_description":"a/b <credit>",
	 "outcome":{"currency":"usdttrc20","amount":19.5},"created_at":"2024-01-01T00:00:00.000Z"} `
	if _, err := p.ParseWebhook(nowHdr(sig), []byte(reordered)); err != nil {
		t.Fatalf("reordered rejected: %v", err)
	}

	for name, h := range map[string]http.Header{
		"wrong":   nowHdr(hmac512Hex("other", nowCanon)),
		"missing": nowHdr(""),
		"non-hex": nowHdr("xyz"),
		"sha256":  nowHdr(hmac256Hex("ipn_secret", []byte(nowCanon))),
	} {
		if _, err := p.ParseWebhook(h, []byte(nowBody)); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	tampered := strings.Replace(nowBody, `"price_amount":20`, `"price_amount":1`, 1)
	if _, err := p.ParseWebhook(nowHdr(sig), []byte(tampered)); !errors.Is(err, ErrBadSignature) {
		t.Errorf("tampered: err = %v", err)
	}
	// Invalid JSON.
	if _, err := p.ParseWebhook(nowHdr(sig), []byte("{bad")); err == nil {
		t.Error("invalid json should error")
	}
}

func TestNOWPaymentsStatusMapping(t *testing.T) {
	p := newNow("")
	for status, kind := range map[string]EventKind{
		"finished":       EventPaid,
		"FINISHED":       EventPaid,
		"failed":         EventFailed,
		"refunded":       EventFailed,
		"expired":        EventExpired,
		"partially_paid": EventIgnore,
		"waiting":        EventIgnore,
		"confirming":     EventIgnore,
		"sending":        EventIgnore,
	} {
		body := `{"payment_id":1,"invoice_id":"77","payment_status":"` + status + `","order_id":"o","price_amount":"12.34","price_currency":"usd"}`
		sig, err := IPNSignature("ipn_secret", []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		ev, err := p.ParseWebhook(nowHdr(sig), []byte(body))
		if err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		if ev.Kind != kind {
			t.Errorf("%s: kind = %v, want %v", status, ev.Kind, kind)
		}
		if ev.AmountMinor != 1234 || ev.ProviderRef != "77" || ev.Raw != status {
			t.Errorf("%s: event = %+v", status, ev)
		}
	}
}

func TestNOWPaymentsAmountRounding(t *testing.T) {
	p := newNow("")
	for amt, want := range map[string]int64{"20": 2000, "2.50": 250, "19.99": 1999, "0.29": 29, "1.15": 115, "0": 0} {
		body := `{"payment_status":"finished","order_id":"o","price_amount":` + amt + `,"price_currency":"usd"}`
		sig, _ := IPNSignature("ipn_secret", []byte(body))
		ev, err := p.ParseWebhook(nowHdr(sig), []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if ev.AmountMinor != want {
			t.Errorf("price_amount %s -> %d, want %d", amt, ev.AmountMinor, want)
		}
	}
}

// ---------- usdToMinor ----------

func TestUSDToMinor(t *testing.T) {
	cases := []struct {
		name  string
		micro int64
		rate  float64
		want  int64
	}{
		{"usd 20", 20_000_000, 1, 2000},
		{"inr 84 on 20", 20_000_000, 84, 168000},
		{"84.1 on 5", 5_000_000, 84.1, 42050},
		{"fractional paise rounds up", 1_000_001, 1, 101},
		{"one micro", 1, 1, 1},
		{"fractional inr", 10_000_000, 83.333, 83333},
		{"exact cents no bump", 19_990_000, 1, 1999},
		{"0.1 usd at 83.1", 100_000, 83.1, 831},
		{"7.35 usd at 3.67", 7_350_000, 3.67, 2698}, // 2697.45 -> 2698
	}
	for _, tc := range cases {
		got, err := usdToMinor(tc.micro, tc.rate)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestUSDToMinorInvalid(t *testing.T) {
	inf := 1.0
	for i := 0; i < 2000; i++ {
		inf *= 10
	}
	nan := inf - inf
	for name, tc := range map[string]struct {
		micro int64
		rate  float64
	}{
		"zero rate":      {1_000_000, 0},
		"negative rate":  {1_000_000, -84},
		"nan rate":       {1_000_000, nan},
		"inf rate":       {1_000_000, inf},
		"zero price":     {0, 1},
		"negative price": {-5, 1},
		"overflow":       {1_000_000_000_000, 1e18},
	} {
		if v, err := usdToMinor(tc.micro, tc.rate); err == nil {
			t.Errorf("%s: expected error, got %d", name, v)
		}
	}
}

func TestPriceMinorViaProviders(t *testing.T) {
	if v, err := newRzp("").PriceMinor(20_000_000); err != nil || v != 168000 {
		t.Fatalf("razorpay = %d, %v", v, err)
	}
	if v, err := newNow("").PriceMinor(20_000_000); err != nil || v != 2000 {
		t.Fatalf("nowpayments = %d, %v", v, err)
	}
}

// ---------- Config / Event helpers ----------

func TestConfigURLs(t *testing.T) {
	c := Config{PublicURL: "https://x.io///"}
	if got := c.ReturnURL("o1"); got != "https://x.io/dashboard/billing?order=o1" {
		t.Fatal(got)
	}
	if got := c.WebhookURL("razorpay"); got != "https://x.io/api/billing/webhook/razorpay" {
		t.Fatal(got)
	}
	if c.client() == nil || c.client().Timeout == 0 {
		t.Fatal("default client should have a timeout")
	}
	hc := &http.Client{}
	if (Config{HTTPClient: hc}).client() != hc {
		t.Fatal("custom client not used")
	}
}

func TestEventKindString(t *testing.T) {
	for k, s := range map[EventKind]string{EventIgnore: "ignore", EventPaid: "paid", EventFailed: "failed", EventExpired: "expired"} {
		if k.String() != s {
			t.Errorf("%d -> %q", k, k.String())
		}
	}
}

// ---------- FromEnv ----------

var allEnv = []string{
	"NX_PUBLIC_URL", "NX_RAZORPAY_KEY_ID", "NX_RAZORPAY_KEY_SECRET", "NX_RAZORPAY_WEBHOOK_SECRET",
	"NX_RAZORPAY_CURRENCY", "NX_RAZORPAY_FX_RATE",
	"NX_NOWPAYMENTS_API_KEY", "NX_NOWPAYMENTS_IPN_SECRET", "NX_NOWPAYMENTS_SANDBOX",
}

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range allEnv {
		t.Setenv(k, "")
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestFromEnvNothingSet(t *testing.T) {
	setEnv(t, nil)
	p, w := FromEnv(nil)
	if len(p) != 0 || len(w) != 0 {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
	// Public URL alone is not a reason to warn.
	setEnv(t, map[string]string{"NX_PUBLIC_URL": "https://x"})
	p, w = FromEnv(nil)
	if len(p) != 0 || len(w) != 0 {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
}

func TestFromEnvPartialRazorpay(t *testing.T) {
	setEnv(t, map[string]string{"NX_PUBLIC_URL": "https://x", "NX_RAZORPAY_KEY_ID": "id", "NX_RAZORPAY_KEY_SECRET": "s"})
	p, w := FromEnv(nil)
	if len(p) != 0 || len(w) != 1 || !strings.Contains(w[0], "NX_RAZORPAY_WEBHOOK_SECRET") {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
}

func TestFromEnvPartialNOWPayments(t *testing.T) {
	setEnv(t, map[string]string{"NX_PUBLIC_URL": "https://x", "NX_NOWPAYMENTS_API_KEY": "k"})
	p, w := FromEnv(nil)
	if len(p) != 0 || len(w) != 1 || !strings.Contains(w[0], "NX_NOWPAYMENTS_IPN_SECRET") {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
}

func TestFromEnvMissingPublicURL(t *testing.T) {
	setEnv(t, map[string]string{
		"NX_RAZORPAY_KEY_ID": "id", "NX_RAZORPAY_KEY_SECRET": "s", "NX_RAZORPAY_WEBHOOK_SECRET": "w", "NX_RAZORPAY_FX_RATE": "84",
		"NX_NOWPAYMENTS_API_KEY": "k", "NX_NOWPAYMENTS_IPN_SECRET": "i",
	})
	p, w := FromEnv(nil)
	if len(p) != 0 || len(w) != 2 {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
	for _, s := range w {
		if !strings.Contains(s, "NX_PUBLIC_URL") {
			t.Errorf("warning %q should mention NX_PUBLIC_URL", s)
		}
	}
}

func TestFromEnvINRWithoutFXRate(t *testing.T) {
	base := map[string]string{
		"NX_PUBLIC_URL": "https://x", "NX_RAZORPAY_KEY_ID": "id", "NX_RAZORPAY_KEY_SECRET": "s", "NX_RAZORPAY_WEBHOOK_SECRET": "w",
	}
	for name, rate := range map[string]string{"unset": "", "garbage": "abc", "zero": "0", "negative": "-3"} {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{"NX_RAZORPAY_FX_RATE": rate}
			for k, v := range base {
				env[k] = v
			}
			setEnv(t, env)
			p, w := FromEnv(nil)
			if len(p) != 0 || len(w) != 1 || !strings.Contains(w[0], "NX_RAZORPAY_FX_RATE") {
				t.Fatalf("providers=%v warnings=%v", p, w)
			}
		})
	}
}

func TestFromEnvFullConfig(t *testing.T) {
	setEnv(t, map[string]string{
		"NX_PUBLIC_URL": " https://nx.example.com/ ", "NX_RAZORPAY_KEY_ID": "id", "NX_RAZORPAY_KEY_SECRET": "s",
		"NX_RAZORPAY_WEBHOOK_SECRET": "w", "NX_RAZORPAY_FX_RATE": "84.1",
		"NX_NOWPAYMENTS_API_KEY": "k", "NX_NOWPAYMENTS_IPN_SECRET": "i",
	})
	p, w := FromEnv(nil)
	if len(w) != 0 || len(p) != 2 {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
	if p[0].Name() != "razorpay" || p[0].Currency() != "INR" {
		t.Errorf("p0 = %s/%s", p[0].Name(), p[0].Currency())
	}
	if p[1].Name() != "nowpayments" || p[1].Currency() != "USD" {
		t.Errorf("p1 = %s/%s", p[1].Name(), p[1].Currency())
	}
	if v, err := p[0].PriceMinor(5_000_000); err != nil || v != 42050 {
		t.Errorf("rzp PriceMinor = %d, %v", v, err)
	}
	if got := p[0].(*Razorpay).cfg.ReturnURL("o"); got != "https://nx.example.com/dashboard/billing?order=o" {
		t.Errorf("public url not trimmed: %s", got)
	}
	if got := p[1].(*NOWPayments).opt.BaseURL; got != "https://api.nowpayments.io/v1" {
		t.Errorf("prod base = %s", got)
	}
}

func TestFromEnvRazorpayUSDNeedsNoRate(t *testing.T) {
	setEnv(t, map[string]string{
		"NX_PUBLIC_URL": "https://x", "NX_RAZORPAY_KEY_ID": "id", "NX_RAZORPAY_KEY_SECRET": "s",
		"NX_RAZORPAY_WEBHOOK_SECRET": "w", "NX_RAZORPAY_CURRENCY": "usd",
	})
	p, w := FromEnv(nil)
	if len(w) != 0 || len(p) != 1 || p[0].Currency() != "USD" {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
	if v, _ := p[0].PriceMinor(20_000_000); v != 2000 {
		t.Fatalf("USD price = %d", v)
	}
}

func TestFromEnvNOWPaymentsSandbox(t *testing.T) {
	setEnv(t, map[string]string{
		"NX_PUBLIC_URL": "https://x", "NX_NOWPAYMENTS_API_KEY": "k", "NX_NOWPAYMENTS_IPN_SECRET": "i",
		"NX_NOWPAYMENTS_SANDBOX": "1",
	})
	p, w := FromEnv(nil)
	if len(w) != 0 || len(p) != 1 {
		t.Fatalf("providers=%v warnings=%v", p, w)
	}
	if got := p[0].(*NOWPayments).opt.BaseURL; got != "https://api-sandbox.nowpayments.io/v1" {
		t.Fatalf("sandbox base = %s", got)
	}
}

func TestFromEnvPassesHTTPClient(t *testing.T) {
	setEnv(t, map[string]string{
		"NX_PUBLIC_URL": "https://x", "NX_NOWPAYMENTS_API_KEY": "k", "NX_NOWPAYMENTS_IPN_SECRET": "i",
	})
	hc := &http.Client{}
	p, _ := FromEnv(hc)
	if p[0].(*NOWPayments).cfg.HTTPClient != hc {
		t.Fatal("http client not propagated")
	}
}
