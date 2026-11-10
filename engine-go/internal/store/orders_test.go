package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

func validOrder(userID, id string) contracts.PaymentOrder {
	return contracts.PaymentOrder{
		ID:             id,
		UserID:         userID,
		Provider:       "nowpayments",
		ProductID:      "pack-10",
		CreditMicroUSD: 10_000_000,
		PriceMinor:     1000,
		Currency:       "USD",
	}
}

func mustBalance(t *testing.T, s *Store, userID string) int64 {
	t.Helper()
	bal, err := s.CreditBalance(context.Background(), userID)
	if err != nil {
		t.Fatalf("CreditBalance: %v", err)
	}
	return bal
}

func TestCreateOrder_Validation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o1@example.com")

	tests := []struct {
		name   string
		mutate func(o *contracts.PaymentOrder)
		isID   bool
	}{
		{"bad user id", func(o *contracts.PaymentOrder) { o.UserID = "../etc" }, true},
		{"empty user id", func(o *contracts.PaymentOrder) { o.UserID = "" }, true},
		{"missing id", func(o *contracts.PaymentOrder) { o.ID = "" }, false},
		{"missing provider", func(o *contracts.PaymentOrder) { o.Provider = "" }, false},
		{"missing currency", func(o *contracts.PaymentOrder) { o.Currency = "" }, false},
		{"zero credit", func(o *contracts.PaymentOrder) { o.CreditMicroUSD = 0 }, false},
		{"negative credit", func(o *contracts.PaymentOrder) { o.CreditMicroUSD = -5 }, false},
		{"credit over cap", func(o *contracts.PaymentOrder) { o.CreditMicroUSD = MaxCreditPerCall + 1 }, false},
		{"zero price", func(o *contracts.PaymentOrder) { o.PriceMinor = 0 }, false},
		{"negative price", func(o *contracts.PaymentOrder) { o.PriceMinor = -1 }, false},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := validOrder(u.ID, fmt.Sprintf("ord-v-%d", i))
			tc.mutate(&o)
			err := s.CreateOrder(ctx, o)
			if err == nil {
				t.Fatal("expected error")
			}
			if tc.isID && !errors.Is(err, ErrInvalidUserID) {
				t.Fatalf("err = %v, want ErrInvalidUserID", err)
			}
			if errors.Is(err, ErrOrderExists) {
				t.Fatalf("validation error must not be ErrOrderExists")
			}
		})
	}
}

func TestCreateOrder_DefaultsAndRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o2@example.com")

	before := time.Now().UTC().Add(-2 * time.Second)
	if err := s.CreateOrder(ctx, validOrder(u.ID, "ord-1")); err != nil {
		t.Fatal(err)
	}
	got, err := s.OrderByID(ctx, "ord-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != contracts.OrderPending {
		t.Errorf("status = %q, want pending", got.Status)
	}
	if got.UserID != u.ID || got.Provider != "nowpayments" || got.ProductID != "pack-10" ||
		got.CreditMicroUSD != 10_000_000 || got.PriceMinor != 1000 || got.Currency != "USD" {
		t.Errorf("round trip mismatch: %+v", got)
	}
	if got.ProviderRef != "" || got.CheckoutURL != "" || got.ProviderPaymentID != "" {
		t.Errorf("expected empty optional fields: %+v", got)
	}
	if got.CreatedAt.Before(before) || got.CreatedAt.After(time.Now().Add(2*time.Second)) {
		t.Errorf("CreatedAt = %v out of range", got.CreatedAt)
	}
	if !got.PaidAt.IsZero() {
		t.Errorf("PaidAt should be zero, got %v", got.PaidAt)
	}
	if _, err := s.OrderByID(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("OrderByID unknown = %v, want ErrNotFound", err)
	}
}

func TestCreateOrder_DuplicateID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o3@example.com")
	if err := s.CreateOrder(ctx, validOrder(u.ID, "dup")); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOrder(ctx, validOrder(u.ID, "dup")); !errors.Is(err, ErrOrderExists) {
		t.Fatalf("err = %v, want ErrOrderExists", err)
	}
}

func TestCreateOrder_DuplicateProviderRefAtCreate(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o3b@example.com")
	a := validOrder(u.ID, "a")
	a.ProviderRef = "ref-x"
	b := validOrder(u.ID, "b")
	b.ProviderRef = "ref-x"
	if err := s.CreateOrder(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOrder(ctx, b); !errors.Is(err, ErrOrderExists) {
		t.Fatalf("err = %v, want ErrOrderExists", err)
	}
}

func TestSetOrderCheckout_AndLookup(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o4@example.com")
	for _, id := range []string{"a", "b"} {
		if err := s.CreateOrder(ctx, validOrder(u.ID, id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetOrderCheckout(ctx, "a", "inv-1", "https://pay.example/inv-1"); err != nil {
		t.Fatal(err)
	}
	got, err := s.OrderByProviderRef(ctx, "nowpayments", "inv-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "a" || got.ProviderRef != "inv-1" || got.CheckoutURL != "https://pay.example/inv-1" {
		t.Errorf("lookup mismatch: %+v", got)
	}

	// Provider is part of the lookup key.
	if _, err := s.OrderByProviderRef(ctx, "razorpay", "inv-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("other provider = %v, want ErrNotFound", err)
	}
	if _, err := s.OrderByProviderRef(ctx, "nowpayments", "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing ref = %v, want ErrNotFound", err)
	}
	// Empty ref must never match orders that have no ref yet (NULL).
	if _, err := s.OrderByProviderRef(ctx, "nowpayments", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("empty ref = %v, want ErrNotFound", err)
	}

	// Duplicate provider_ref across orders.
	if err := s.SetOrderCheckout(ctx, "b", "inv-1", "https://pay.example/other"); !errors.Is(err, ErrOrderExists) {
		t.Fatalf("dup ref = %v, want ErrOrderExists", err)
	}
	// "b" must be unchanged.
	b, _ := s.OrderByID(ctx, "b")
	if b.ProviderRef != "" || b.CheckoutURL != "" {
		t.Errorf("failed SetOrderCheckout mutated order: %+v", b)
	}

	// Re-setting the same order's own ref is fine.
	if err := s.SetOrderCheckout(ctx, "a", "inv-1", "https://pay.example/v2"); err != nil {
		t.Errorf("idempotent re-set: %v", err)
	}

	// Unknown order id.
	if err := s.SetOrderCheckout(ctx, "ghost", "inv-9", "u"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id = %v, want ErrNotFound", err)
	}
}

func TestSameProviderRefDifferentProviders(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o4b@example.com")
	a := validOrder(u.ID, "a")
	b := validOrder(u.ID, "b")
	b.Provider = "razorpay"
	for _, o := range []contracts.PaymentOrder{a, b} {
		if err := s.CreateOrder(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetOrderCheckout(ctx, "a", "same", ""); err != nil {
		t.Fatal(err)
	}
	// Note: schema may enforce uniqueness on provider_ref alone or on
	// (provider, provider_ref). Either way, lookup must be correct if allowed.
	if err := s.SetOrderCheckout(ctx, "b", "same", ""); err != nil {
		if !errors.Is(err, ErrOrderExists) {
			t.Fatalf("unexpected err: %v", err)
		}
		return
	}
	ga, err := s.OrderByProviderRef(ctx, "nowpayments", "same")
	if err != nil || ga.ID != "a" {
		t.Errorf("nowpayments lookup = %+v, %v", ga, err)
	}
	gb, err := s.OrderByProviderRef(ctx, "razorpay", "same")
	if err != nil || gb.ID != "b" {
		t.Errorf("razorpay lookup = %+v, %v", gb, err)
	}
}

func TestCompleteOrder_CreditsExactlyOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o5@example.com")
	if err := s.AddCredit(ctx, u.ID, 500); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOrder(ctx, validOrder(u.ID, "ord")); err != nil {
		t.Fatal(err)
	}

	credited, err := s.CompleteOrder(ctx, "ord", "pay-1")
	if err != nil || !credited {
		t.Fatalf("first = %v, %v; want true,nil", credited, err)
	}
	if bal := mustBalance(t, s, u.ID); bal != 500+10_000_000 {
		t.Fatalf("balance = %d, want %d", bal, 500+10_000_000)
	}
	o, _ := s.OrderByID(ctx, "ord")
	if o.Status != contracts.OrderPaid || o.ProviderPaymentID != "pay-1" || o.PaidAt.IsZero() {
		t.Errorf("order after complete: %+v", o)
	}

	credited, err = s.CompleteOrder(ctx, "ord", "pay-2")
	if err != nil || credited {
		t.Fatalf("second = %v, %v; want false,nil", credited, err)
	}
	if bal := mustBalance(t, s, u.ID); bal != 500+10_000_000 {
		t.Fatalf("balance changed on replay: %d", bal)
	}
	o, _ = s.OrderByID(ctx, "ord")
	if o.ProviderPaymentID != "pay-1" {
		t.Errorf("replay overwrote provider_payment_id: %q", o.ProviderPaymentID)
	}
}

func TestCompleteOrder_Unknown(t *testing.T) {
	s := newTestStore(t)
	credited, err := s.CompleteOrder(context.Background(), "ghost", "p")
	if !errors.Is(err, ErrNotFound) || credited {
		t.Fatalf("got %v, %v; want false, ErrNotFound", credited, err)
	}
}

func TestCompleteOrder_EmptyPaymentID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o5b@example.com")
	if err := s.CreateOrder(ctx, validOrder(u.ID, "ord")); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CompleteOrder(ctx, "ord", ""); err != nil || !ok {
		t.Fatalf("got %v, %v", ok, err)
	}
	o, _ := s.OrderByID(ctx, "ord")
	if o.Status != contracts.OrderPaid || o.ProviderPaymentID != "" {
		t.Errorf("order: %+v", o)
	}
}

func TestCompleteOrder_FailedAndExpiredCanStillComplete(t *testing.T) {
	for _, st := range []string{contracts.OrderFailed, contracts.OrderExpired} {
		t.Run(st, func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			u := mkUser(t, s, "o6@example.com")
			if err := s.CreateOrder(ctx, validOrder(u.ID, "ord")); err != nil {
				t.Fatal(err)
			}
			if err := s.MarkOrder(ctx, "ord", st); err != nil {
				t.Fatal(err)
			}
			if o, _ := s.OrderByID(ctx, "ord"); o.Status != st {
				t.Fatalf("status = %q, want %q", o.Status, st)
			}
			ok, err := s.CompleteOrder(ctx, "ord", "late")
			if err != nil || !ok {
				t.Fatalf("late complete = %v, %v", ok, err)
			}
			if bal := mustBalance(t, s, u.ID); bal != 10_000_000 {
				t.Fatalf("balance = %d", bal)
			}
			if o, _ := s.OrderByID(ctx, "ord"); o.Status != contracts.OrderPaid {
				t.Errorf("status = %q, want paid", o.Status)
			}
		})
	}
}

func TestMarkOrder(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "o7@example.com")
	for _, id := range []string{"p", "paid", "f"} {
		if err := s.CreateOrder(ctx, validOrder(u.ID, id)); err != nil {
			t.Fatal(err)
		}
	}

	// Invalid statuses are rejected and change nothing.
	for _, bad := range []string{"", "paid", "pending", "refunded", "FAILED"} {
		if err := s.MarkOrder(ctx, "p", bad); err == nil {
			t.Errorf("MarkOrder(%q) expected error", bad)
		}
	}
	if o, _ := s.OrderByID(ctx, "p"); o.Status != contracts.OrderPending {
		t.Fatalf("status = %q after invalid marks", o.Status)
	}

	// pending -> expired.
	if err := s.MarkOrder(ctx, "p", contracts.OrderExpired); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.OrderByID(ctx, "p"); o.Status != contracts.OrderExpired {
		t.Errorf("status = %q, want expired", o.Status)
	}
	// Only pending moves: expired -> failed is a no-op.
	if err := s.MarkOrder(ctx, "p", contracts.OrderFailed); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.OrderByID(ctx, "p"); o.Status != contracts.OrderExpired {
		t.Errorf("non-pending order moved to %q", o.Status)
	}

	// Paid orders are never un-paid.
	if ok, err := s.CompleteOrder(ctx, "paid", "x"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for _, st := range []string{contracts.OrderFailed, contracts.OrderExpired} {
		if err := s.MarkOrder(ctx, "paid", st); err != nil {
			t.Fatal(err)
		}
		if o, _ := s.OrderByID(ctx, "paid"); o.Status != contracts.OrderPaid {
			t.Fatalf("paid order became %q", o.Status)
		}
	}

	// pending -> failed.
	if err := s.MarkOrder(ctx, "f", contracts.OrderFailed); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.OrderByID(ctx, "f"); o.Status != contracts.OrderFailed {
		t.Errorf("status = %q, want failed", o.Status)
	}

	// Unknown order id is a silent no-op per the doc comment.
	if err := s.MarkOrder(ctx, "ghost", contracts.OrderFailed); err != nil {
		t.Errorf("unknown id: %v", err)
	}
}

func TestListOrders(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u1 := mkUser(t, s, "l1@example.com")
	u2 := mkUser(t, s, "l2@example.com")

	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	for i := 0; i < 5; i++ {
		o := validOrder(u1.ID, fmt.Sprintf("u1-%d", i))
		o.CreatedAt = base.Add(time.Duration(i) * time.Minute)
		if err := s.CreateOrder(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	// Same-second tie: later insert should come first (rowid DESC).
	t1 := validOrder(u1.ID, "u1-tie-a")
	t1.CreatedAt = base.Add(10 * time.Minute)
	t2 := validOrder(u1.ID, "u1-tie-b")
	t2.CreatedAt = base.Add(10 * time.Minute)
	for _, o := range []contracts.PaymentOrder{t1, t2} {
		if err := s.CreateOrder(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateOrder(ctx, validOrder(u2.ID, "u2-0")); err != nil {
		t.Fatal(err)
	}

	got, err := s.ListOrders(ctx, u1.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"u1-tie-b", "u1-tie-a", "u1-4", "u1-3", "u1-2", "u1-1", "u1-0"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i, o := range got {
		if o.ID != want[i] {
			t.Errorf("pos %d = %s, want %s", i, o.ID, want[i])
		}
		if o.UserID != u1.ID {
			t.Errorf("leaked order of another user: %+v", o)
		}
	}

	lim, err := s.ListOrders(ctx, u1.ID, 3)
	if err != nil || len(lim) != 3 || lim[0].ID != "u1-tie-b" {
		t.Errorf("limit 3 = %v, %v", ids(lim), err)
	}
	// Out-of-range limits fall back to the default (50), returning all 7.
	for _, l := range []int{-1, 0, 201, 1000} {
		r, err := s.ListOrders(ctx, u1.ID, l)
		if err != nil || len(r) != 7 {
			t.Errorf("limit %d -> %d rows, %v", l, len(r), err)
		}
	}

	other, err := s.ListOrders(ctx, u2.ID, 10)
	if err != nil || len(other) != 1 || other[0].ID != "u2-0" {
		t.Errorf("u2 = %v, %v", ids(other), err)
	}

	u3 := mkUser(t, s, "l3@example.com")
	empty, err := s.ListOrders(ctx, u3.ID, 10)
	if err != nil || len(empty) != 0 {
		t.Errorf("empty user = %v, %v", ids(empty), err)
	}

	if _, err := s.ListOrders(ctx, "bad/id", 10); !errors.Is(err, ErrInvalidUserID) {
		t.Errorf("bad user = %v, want ErrInvalidUserID", err)
	}
}

func ids(os []contracts.PaymentOrder) []string {
	out := make([]string, len(os))
	for i, o := range os {
		out[i] = o.ID
	}
	return out
}

func TestCompleteOrder_Concurrent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "c1@example.com")
	if err := s.CreateOrder(ctx, validOrder(u.ID, "ord")); err != nil {
		t.Fatal(err)
	}

	const n = 20
	var (
		wg       sync.WaitGroup
		credited atomic.Int32
		errs     = make(chan error, n)
		start    = make(chan struct{})
	)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ok, err := s.CompleteOrder(ctx, "ord", fmt.Sprintf("pay-%d", i))
			if err != nil {
				errs <- err
				return
			}
			if ok {
				credited.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("CompleteOrder error: %v", err)
	}
	if c := credited.Load(); c != 1 {
		t.Errorf("credited %d times, want exactly 1", c)
	}
	if bal := mustBalance(t, s, u.ID); bal != 10_000_000 {
		t.Fatalf("balance = %d, want 10000000", bal)
	}
}

func TestCompleteOrder_CreditOverflow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := mkUser(t, s, "ov@example.com")
	// Fill the balance close to MaxInt64 via repeated capped AddCredit is
	// impractical; set it directly.
	if _, err := s.control.ExecContext(ctx,
		`UPDATE credits SET balance_microusd = ? WHERE user_id = ?`, int64(9223372036854775807), u.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOrder(ctx, validOrder(u.ID, "ord")); err != nil {
		t.Fatal(err)
	}
	ok, err := s.CompleteOrder(ctx, "ord", "p")
	if !errors.Is(err, ErrCreditOverflow) || ok {
		t.Fatalf("got %v, %v; want false, ErrCreditOverflow", ok, err)
	}
	// Transaction must roll back: order stays unpaid so it can be retried.
	if o, _ := s.OrderByID(ctx, "ord"); o.Status != contracts.OrderPending || !o.PaidAt.IsZero() {
		t.Errorf("order not rolled back: %+v", o)
	}
}
