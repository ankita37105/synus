package keyd

import (
	"context"
	"errors"
	"time"

	"github.com/synus/hub/internal/connectors"
)

// NarrowStore adapts a DB to the connectors.Store the custodian Manager inside
// keyd needs. It exposes connector reads and updates of blob/status only (the
// KEYD.md 4.2 contract): every other write is refused, so a bug in the
// custodian cannot alter connector metadata, delete rows or touch other tables.
func NarrowStore(db DB) connectors.Store { return &narrowStore{db: db} }

var errNarrow = errors.New("keyd: operation not permitted for the key service")

type narrowStore struct{ db DB }

func (n *narrowStore) GetConnector(ctx context.Context, userID, id string) (connectors.Record, error) {
	return n.db.GetConnector(ctx, userID, id)
}

// UpdateConnector keeps every column except blob, status and the timestamp.
func (n *narrowStore) UpdateConnector(ctx context.Context, r connectors.Record, prev []byte) error {
	cur, err := n.db.GetConnector(ctx, r.UserID, r.ID)
	if err != nil {
		return err
	}
	next := cur
	next.Blob, next.Status, next.UpdatedAt = r.Blob, r.Status, r.UpdatedAt
	return n.db.UpdateConnector(ctx, next, prev)
}

func (n *narrowStore) LockConnector(ctx context.Context, userID, id string) (func(), error) {
	if rl, ok := n.db.(connectors.RefreshLocker); ok {
		return rl.LockConnector(ctx, userID, id)
	}
	return func() {}, nil
}

func (n *narrowStore) PutConnector(context.Context, connectors.Record) error { return errNarrow }
func (n *narrowStore) ListConnectors(context.Context, string) ([]connectors.Record, error) {
	return nil, errNarrow
}
func (n *narrowStore) DeleteConnector(context.Context, string, string) error { return errNarrow }
func (n *narrowStore) PutPending(context.Context, connectors.Pending) error  { return errNarrow }
func (n *narrowStore) TakePending(context.Context, string, time.Time) (connectors.Pending, error) {
	return connectors.Pending{}, errNarrow
}
func (n *narrowStore) PutClient(context.Context, string, string, []byte) error { return errNarrow }
func (n *narrowStore) GetClient(context.Context, string, string) ([]byte, error) {
	return nil, errNarrow
}
func (n *narrowStore) AddAudit(context.Context, connectors.AuditEntry) error { return errNarrow }
