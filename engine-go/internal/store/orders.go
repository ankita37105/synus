package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// Compile-time check: *Store settles payment orders.
var _ contracts.OrderStore = (*Store)(nil)

// ErrOrderExists is returned by CreateOrder/SetOrderCheckout when the order id
// or the provider reference is already taken.
var ErrOrderExists = errors.New("store: order already exists")

const orderCols = `id, user_id, provider, COALESCE(provider_ref,''), product_id,
	credit_microusd, price_minor, currency, status, COALESCE(provider_payment_id,''),
	COALESCE(checkout_url,''), created_at, COALESCE(paid_at,0)`

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// CreateOrder inserts a new order (normally pending, without a provider ref
// yet — see SetOrderCheckout).
func (s *Store) CreateOrder(ctx context.Context, o contracts.PaymentOrder) error {
	if err := validateUserID(o.UserID); err != nil {
		return err
	}
	if o.ID == "" || o.Provider == "" || o.Currency == "" {
		return fmt.Errorf("store: order id, provider and currency are required")
	}
	if o.CreditMicroUSD <= 0 || o.CreditMicroUSD > MaxCreditPerCall {
		return fmt.Errorf("store: order credit %d out of range", o.CreditMicroUSD)
	}
	if o.PriceMinor <= 0 {
		return fmt.Errorf("store: order price must be positive")
	}
	if o.Status == "" {
		o.Status = contracts.OrderPending
	}
	if o.CreatedAt.IsZero() {
		o.CreatedAt = time.Now().UTC()
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO payment_orders(id, user_id, provider, provider_ref, product_id,
		   credit_microusd, price_minor, currency, status, checkout_url, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		o.ID, o.UserID, o.Provider, nullIfEmpty(o.ProviderRef), o.ProductID,
		o.CreditMicroUSD, o.PriceMinor, o.Currency, o.Status, nullIfEmpty(o.CheckoutURL),
		o.CreatedAt.Unix(),
	)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrOrderExists
		}
		return fmt.Errorf("store: insert order: %w", err)
	}
	return nil
}

// SetOrderCheckout records the provider's checkout id and hosted URL.
func (s *Store) SetOrderCheckout(ctx context.Context, orderID, providerRef, checkoutURL string) error {
	res, err := s.control.ExecContext(ctx,
		`UPDATE payment_orders SET provider_ref = ?, checkout_url = ? WHERE id = ?`,
		nullIfEmpty(providerRef), nullIfEmpty(checkoutURL), orderID)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrOrderExists
		}
		return fmt.Errorf("store: set order checkout: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanOrder(row interface{ Scan(...any) error }) (contracts.PaymentOrder, error) {
	var (
		o             contracts.PaymentOrder
		created, paid int64
	)
	err := row.Scan(&o.ID, &o.UserID, &o.Provider, &o.ProviderRef, &o.ProductID,
		&o.CreditMicroUSD, &o.PriceMinor, &o.Currency, &o.Status, &o.ProviderPaymentID,
		&o.CheckoutURL, &created, &paid)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.PaymentOrder{}, ErrNotFound
	}
	if err != nil {
		return contracts.PaymentOrder{}, err
	}
	o.CreatedAt = time.Unix(created, 0).UTC()
	if paid > 0 {
		o.PaidAt = time.Unix(paid, 0).UTC()
	}
	return o, nil
}

// OrderByID returns an order by our id.
func (s *Store) OrderByID(ctx context.Context, orderID string) (contracts.PaymentOrder, error) {
	return scanOrder(s.control.QueryRowContext(ctx,
		`SELECT `+orderCols+` FROM payment_orders WHERE id = ?`, orderID))
}

// OrderByProviderRef returns an order by the provider's checkout id.
func (s *Store) OrderByProviderRef(ctx context.Context, provider, ref string) (contracts.PaymentOrder, error) {
	if ref == "" {
		return contracts.PaymentOrder{}, ErrNotFound
	}
	return scanOrder(s.control.QueryRowContext(ctx,
		`SELECT `+orderCols+` FROM payment_orders WHERE provider = ? AND provider_ref = ?`,
		provider, ref))
}

// ListOrders returns the user's most recent orders, newest first.
func (s *Store) ListOrders(ctx context.Context, userID string, limit int) ([]contracts.PaymentOrder, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.control.QueryContext(ctx,
		`SELECT `+orderCols+` FROM payment_orders WHERE user_id = ?
		 ORDER BY created_at DESC, rowid DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list orders: %w", err)
	}
	defer rows.Close()
	var out []contracts.PaymentOrder
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// CompleteOrder marks an order paid and credits its owner in one transaction.
// A failed/expired order may still complete (the money arrived late), but a
// paid order never completes twice — duplicate or replayed webhooks are a
// no-op returning (false, nil).
func (s *Store) CompleteOrder(ctx context.Context, orderID, providerPaymentID string) (bool, error) {
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var (
		userID string
		credit int64
	)
	err = tx.QueryRowContext(ctx,
		`UPDATE payment_orders
		   SET status = ?, paid_at = ?, provider_payment_id = ?
		 WHERE id = ? AND status <> ?
		 RETURNING user_id, credit_microusd`,
		contracts.OrderPaid, time.Now().Unix(), nullIfEmpty(providerPaymentID),
		orderID, contracts.OrderPaid,
	).Scan(&userID, &credit)
	if errors.Is(err, sql.ErrNoRows) {
		var st string
		e := tx.QueryRowContext(ctx, `SELECT status FROM payment_orders WHERE id = ?`, orderID).Scan(&st)
		if errors.Is(e, sql.ErrNoRows) {
			return false, ErrNotFound
		}
		if e != nil {
			return false, e
		}
		return false, nil // already paid
	}
	if err != nil {
		return false, fmt.Errorf("store: complete order: %w", err)
	}
	if credit <= 0 || credit > MaxCreditPerCall {
		return false, fmt.Errorf("store: order credit %d out of range", credit)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO credits(user_id, balance_microusd) VALUES(?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET
		   balance_microusd = balance_microusd + excluded.balance_microusd
		 WHERE credits.balance_microusd <= ?`,
		userID, credit, math.MaxInt64-credit,
	)
	if err != nil {
		return false, fmt.Errorf("store: credit order: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, ErrCreditOverflow
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// MarkOrder moves a pending order to failed or expired. Orders in any other
// state are left untouched.
func (s *Store) MarkOrder(ctx context.Context, orderID, status string) error {
	if status != contracts.OrderFailed && status != contracts.OrderExpired {
		return fmt.Errorf("store: invalid order status %q", status)
	}
	_, err := s.control.ExecContext(ctx,
		`UPDATE payment_orders SET status = ? WHERE id = ? AND status = ?`,
		status, orderID, contracts.OrderPending)
	if err != nil {
		return fmt.Errorf("store: mark order: %w", err)
	}
	return nil
}
