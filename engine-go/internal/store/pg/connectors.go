package pg

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/connectors"
)

var (
	_ connectors.Store         = (*Store)(nil)
	_ connectors.RefreshLocker = (*Store)(nil)
)

const connCols = `id, user_id, type, label, status, account, scopes, mcp_url, mcp_auth, mcp_header, catalog_id, blob, created_at, updated_at`

func scanConnector(r pgx.Row) (connectors.Record, error) {
	var (
		rec    connectors.Record
		scopes string
		cr, up time.Time
	)
	err := r.Scan(&rec.ID, &rec.UserID, &rec.Type, &rec.Label, &rec.Status, &rec.Account, &scopes,
		&rec.MCPURL, &rec.MCPAuth, &rec.MCPHeader, &rec.CatalogID, &rec.Blob, &cr, &up)
	if errors.Is(err, pgx.ErrNoRows) {
		return connectors.Record{}, connectors.ErrNotFound
	}
	if err != nil {
		return connectors.Record{}, err
	}
	rec.Scopes = []string{}
	_ = json.Unmarshal([]byte(scopes), &rec.Scopes)
	rec.CreatedAt, rec.UpdatedAt = cr.UTC(), up.UTC()
	return rec, nil
}

// PutConnector inserts or replaces a connector row (created_at is kept on replace).
func (s *Store) PutConnector(ctx context.Context, r connectors.Record) error {
	if err := validateUserID(r.UserID); err != nil {
		return err
	}
	scopes, _ := json.Marshal(append([]string{}, r.Scopes...))
	cr := r.CreatedAt
	if cr.IsZero() {
		cr = nowSec()
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO connectors(`+connCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,now())
		 ON CONFLICT (user_id, id) DO UPDATE SET type=EXCLUDED.type, label=EXCLUDED.label, status=EXCLUDED.status,
		   account=EXCLUDED.account, scopes=EXCLUDED.scopes, mcp_url=EXCLUDED.mcp_url, mcp_auth=EXCLUDED.mcp_auth,
		   mcp_header=EXCLUDED.mcp_header, catalog_id=EXCLUDED.catalog_id, blob=EXCLUDED.blob, updated_at=now()`,
		r.ID, r.UserID, r.Type, r.Label, r.Status, r.Account, string(scopes), r.MCPURL, r.MCPAuth, r.MCPHeader,
		r.CatalogID, r.Blob, cr)
	return mapErr("put connector", err)
}

// UpdateConnector replaces an existing row only while its blob still equals
// prevBlob (the blob is re-sealed with fresh nonces on every save, so it is a
// row version). It never inserts: ErrNotFound when the row is gone or changed.
func (s *Store) UpdateConnector(ctx context.Context, r connectors.Record, prevBlob []byte) error {
	if err := validateUserID(r.UserID); err != nil {
		return err
	}
	scopes, _ := json.Marshal(append([]string{}, r.Scopes...))
	tag, err := s.pool.Exec(ctx,
		`UPDATE connectors SET type=$1, label=$2, status=$3, account=$4, scopes=$5, mcp_url=$6, mcp_auth=$7, mcp_header=$8,
		   catalog_id=$9, blob=$10, updated_at=now() WHERE user_id = $11 AND id = $12 AND blob = $13`,
		r.Type, r.Label, r.Status, r.Account, string(scopes), r.MCPURL, r.MCPAuth, r.MCPHeader, r.CatalogID, r.Blob,
		r.UserID, r.ID, prevBlob)
	if err != nil {
		return mapErr("update connector", err)
	}
	if tag.RowsAffected() == 0 {
		return connectors.ErrNotFound
	}
	return nil
}

// connectorLockSlots bounds how many pool connections connector locks may pin
// per Store, so lock holders (which also run queries on the pool while they
// hold the lock) can never exhaust it.
var connectorLockSlots sync.Map // *Store -> chan struct{}

func (s *Store) lockSlots() chan struct{} {
	if v, ok := connectorLockSlots.Load(s); ok {
		return v.(chan struct{})
	}
	n := int(s.pool.Config().MaxConns) / 2
	if n < 1 {
		n = 1
	}
	v, _ := connectorLockSlots.LoadOrStore(s, make(chan struct{}, n))
	return v.(chan struct{})
}

// connectorLockWait caps how long LockConnector waits for another replica.
const connectorLockWait = 45 * time.Second

// LockConnector takes a session-level advisory lock for the connector on a
// dedicated connection, serializing token refreshes, reconnects and deletes
// across hub replicas (connectors.RefreshLocker). unlock releases it; if the
// unlock cannot be confirmed the connection is closed, which drops the lock.
func (s *Store) LockConnector(ctx context.Context, userID, id string) (func(), error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, connectorLockWait)
	defer cancel()
	slots := s.lockSlots()
	select {
	case slots <- struct{}{}:
	case <-wctx.Done():
		return nil, mapErr("lock connector", wctx.Err())
	}
	conn, err := s.pool.Acquire(wctx)
	if err != nil {
		<-slots
		return nil, mapErr("lock connector", err)
	}
	key := "synus:connector:" + userID + "|" + id
	if _, err := conn.Exec(wctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, key); err != nil {
		// A cancelled wait may leave the lock state unknown: drop the session.
		_ = conn.Conn().Close(context.Background())
		conn.Release()
		<-slots
		return nil, mapErr("lock connector", err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			uctx, ucancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer ucancel()
			var ok bool
			if err := conn.QueryRow(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key).Scan(&ok); err != nil || !ok {
				_ = conn.Conn().Close(uctx)
			}
			conn.Release()
			<-slots
		})
	}, nil
}

// GetConnector returns one of the user's connectors.
func (s *Store) GetConnector(ctx context.Context, userID, id string) (connectors.Record, error) {
	return scanConnector(s.pool.QueryRow(ctx,
		`SELECT `+connCols+` FROM connectors WHERE user_id = $1 AND id = $2`, userID, id))
}

// ListConnectors lists the user's connectors, oldest first.
func (s *Store) ListConnectors(ctx context.Context, userID string) ([]connectors.Record, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+connCols+` FROM connectors WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, mapErr("list connectors", err)
	}
	defer rows.Close()
	var out []connectors.Record
	for rows.Next() {
		r, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, mapErr("list connectors", rows.Err())
}

// DeleteConnector removes a connector.
func (s *Store) DeleteConnector(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM connectors WHERE user_id = $1 AND id = $2`, userID, id)
	if err != nil {
		return mapErr("delete connector", err)
	}
	if tag.RowsAffected() == 0 {
		return connectors.ErrNotFound
	}
	return nil
}

// PutPending stores an in-flight OAuth authorization, purges expired rows and
// keeps only the user's newest connectors.MaxPendingPerUser flows.
func (s *Store) PutPending(ctx context.Context, p connectors.Pending) error {
	now := p.ExpiresAt.Add(-connectors.PendingTTL)
	if _, err := s.pool.Exec(ctx, `DELETE FROM connector_pending WHERE expires_at < $1`, now); err != nil {
		return mapErr("put pending", err)
	}
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO connector_pending(key, user_id, blob, expires_at) VALUES($1,$2,$3,$4)
		 ON CONFLICT (key) DO UPDATE SET user_id=EXCLUDED.user_id, blob=EXCLUDED.blob, expires_at=EXCLUDED.expires_at`,
		p.Key, p.UserID, p.Blob, p.ExpiresAt); err != nil {
		return mapErr("put pending", err)
	}
	_, err := s.pool.Exec(ctx,
		`DELETE FROM connector_pending WHERE user_id = $1 AND key NOT IN
		   (SELECT key FROM connector_pending WHERE user_id = $1 ORDER BY expires_at DESC, key LIMIT $2)`,
		p.UserID, connectors.MaxPendingPerUser)
	return mapErr("put pending", err)
}

// TakePending returns and removes a pending authorization (single use).
func (s *Store) TakePending(ctx context.Context, key string, now time.Time) (connectors.Pending, error) {
	_, _ = s.pool.Exec(ctx, `DELETE FROM connector_pending WHERE expires_at < $1`, now)
	p := connectors.Pending{Key: key}
	err := s.pool.QueryRow(ctx,
		`DELETE FROM connector_pending WHERE key = $1 RETURNING user_id, blob, expires_at`, key).Scan(&p.UserID, &p.Blob, &p.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return connectors.Pending{}, connectors.ErrNotFound
	}
	if err != nil {
		return connectors.Pending{}, mapErr("take pending", err)
	}
	p.ExpiresAt = p.ExpiresAt.UTC()
	if p.ExpiresAt.Before(now) {
		return connectors.Pending{}, connectors.ErrNotFound
	}
	return p, nil
}

// PutClient stores a dynamically registered OAuth client.
func (s *Store) PutClient(ctx context.Context, userID, server string, blob []byte) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO connector_clients(user_id, server, blob) VALUES($1,$2,$3)
		 ON CONFLICT (user_id, server) DO UPDATE SET blob=EXCLUDED.blob, updated_at=now()`, userID, server, blob)
	return mapErr("put client", err)
}

// GetClient returns the registered client blob.
func (s *Store) GetClient(ctx context.Context, userID, server string) ([]byte, error) {
	var b []byte
	err := s.pool.QueryRow(ctx,
		`SELECT blob FROM connector_clients WHERE user_id = $1 AND server = $2`, userID, server).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, connectors.ErrNotFound
	}
	return b, mapErr("get client", err)
}

// AddAudit appends a connector call to the audit trail.
func (s *Store) AddAudit(ctx context.Context, e connectors.AuditEntry) error {
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO connector_audit(user_id, connector_id, tool, task_id, at) VALUES($1,$2,$3,$4,$5)`,
		e.UserID, e.ConnectorID, e.Tool, e.TaskID, at)
	return mapErr("add audit", err)
}
