package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/synus/hub/internal/connectors"
)

var _ connectors.Store = (*Store)(nil)

const connCols = `id, user_id, type, label, status, account, scopes, mcp_url, mcp_auth, mcp_header, catalog_id, blob, created_at, updated_at`

func scanConnector(r rowScanner) (connectors.Record, error) {
	var (
		rec    connectors.Record
		scopes string
		cr, up int64
	)
	err := r.Scan(&rec.ID, &rec.UserID, &rec.Type, &rec.Label, &rec.Status, &rec.Account, &scopes,
		&rec.MCPURL, &rec.MCPAuth, &rec.MCPHeader, &rec.CatalogID, &rec.Blob, &cr, &up)
	if errors.Is(err, sql.ErrNoRows) {
		return connectors.Record{}, connectors.ErrNotFound
	}
	if err != nil {
		return connectors.Record{}, err
	}
	rec.Scopes = []string{}
	_ = json.Unmarshal([]byte(scopes), &rec.Scopes)
	rec.CreatedAt, rec.UpdatedAt = time.Unix(cr, 0).UTC(), time.Unix(up, 0).UTC()
	return rec, nil
}

// PutConnector inserts or replaces a connector row (created_at is kept on replace).
func (s *Store) PutConnector(ctx context.Context, r connectors.Record) error {
	if err := validateUserID(r.UserID); err != nil {
		return err
	}
	scopes, _ := json.Marshal(append([]string{}, r.Scopes...))
	now := time.Now().UTC().Unix()
	cr := r.CreatedAt.Unix()
	if r.CreatedAt.IsZero() {
		cr = now
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO connectors(`+connCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(user_id, id) DO UPDATE SET type=excluded.type, label=excluded.label, status=excluded.status,
		   account=excluded.account, scopes=excluded.scopes, mcp_url=excluded.mcp_url, mcp_auth=excluded.mcp_auth,
		   mcp_header=excluded.mcp_header, catalog_id=excluded.catalog_id, blob=excluded.blob, updated_at=excluded.updated_at`,
		r.ID, r.UserID, r.Type, r.Label, r.Status, r.Account, string(scopes), r.MCPURL, r.MCPAuth, r.MCPHeader,
		r.CatalogID, r.Blob, cr, now)
	return err
}

// UpdateConnector replaces an existing row only while its blob still equals
// prevBlob (the blob is re-sealed with fresh nonces on every save, so it is a
// row version). It never inserts: ErrNotFound when the row is gone or changed.
func (s *Store) UpdateConnector(ctx context.Context, r connectors.Record, prevBlob []byte) error {
	if err := validateUserID(r.UserID); err != nil {
		return err
	}
	scopes, _ := json.Marshal(append([]string{}, r.Scopes...))
	res, err := s.control.ExecContext(ctx,
		`UPDATE connectors SET type=?, label=?, status=?, account=?, scopes=?, mcp_url=?, mcp_auth=?, mcp_header=?,
		   catalog_id=?, blob=?, updated_at=? WHERE user_id = ? AND id = ? AND blob = ?`,
		r.Type, r.Label, r.Status, r.Account, string(scopes), r.MCPURL, r.MCPAuth, r.MCPHeader, r.CatalogID, r.Blob,
		time.Now().UTC().Unix(), r.UserID, r.ID, prevBlob)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return connectors.ErrNotFound
	}
	return nil
}

// GetConnector returns one of the user's connectors.
func (s *Store) GetConnector(ctx context.Context, userID, id string) (connectors.Record, error) {
	return scanConnector(s.control.QueryRowContext(ctx,
		`SELECT `+connCols+` FROM connectors WHERE user_id = ? AND id = ?`, userID, id))
}

// ListConnectors lists the user's connectors, oldest first.
func (s *Store) ListConnectors(ctx context.Context, userID string) ([]connectors.Record, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT `+connCols+` FROM connectors WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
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
	return out, rows.Err()
}

// DeleteConnector removes a connector.
func (s *Store) DeleteConnector(ctx context.Context, userID, id string) error {
	res, err := s.control.ExecContext(ctx, `DELETE FROM connectors WHERE user_id = ? AND id = ?`, userID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return connectors.ErrNotFound
	}
	return nil
}

// PutPending stores an in-flight OAuth authorization, purges expired rows and
// keeps only the user's newest connectors.MaxPendingPerUser flows.
func (s *Store) PutPending(ctx context.Context, p connectors.Pending) error {
	now := p.ExpiresAt.Add(-connectors.PendingTTL)
	if _, err := s.control.ExecContext(ctx, `DELETE FROM connector_pending WHERE expires_at < ?`, now.Unix()); err != nil {
		return err
	}
	if _, err := s.control.ExecContext(ctx,
		`INSERT INTO connector_pending(key, user_id, blob, expires_at) VALUES(?,?,?,?)
		 ON CONFLICT(key) DO UPDATE SET user_id=excluded.user_id, blob=excluded.blob, expires_at=excluded.expires_at`,
		p.Key, p.UserID, p.Blob, p.ExpiresAt.Unix()); err != nil {
		return err
	}
	_, err := s.control.ExecContext(ctx,
		`DELETE FROM connector_pending WHERE user_id = ? AND key NOT IN
		   (SELECT key FROM connector_pending WHERE user_id = ? ORDER BY expires_at DESC, key LIMIT ?)`,
		p.UserID, p.UserID, connectors.MaxPendingPerUser)
	return err
}

// TakePending returns and removes a pending authorization (single use).
func (s *Store) TakePending(ctx context.Context, key string, now time.Time) (connectors.Pending, error) {
	_, _ = s.control.ExecContext(ctx, `DELETE FROM connector_pending WHERE expires_at < ?`, now.Unix())
	var (
		p   = connectors.Pending{Key: key}
		exp int64
	)
	err := s.control.QueryRowContext(ctx,
		`DELETE FROM connector_pending WHERE key = ? RETURNING user_id, blob, expires_at`, key).Scan(&p.UserID, &p.Blob, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return connectors.Pending{}, connectors.ErrNotFound
	}
	if err != nil {
		return connectors.Pending{}, err
	}
	p.ExpiresAt = time.Unix(exp, 0).UTC()
	if p.ExpiresAt.Before(now) {
		return connectors.Pending{}, connectors.ErrNotFound
	}
	return p, nil
}

// PutClient stores a dynamically registered OAuth client.
func (s *Store) PutClient(ctx context.Context, userID, server string, blob []byte) error {
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO connector_clients(user_id, server, blob, updated_at) VALUES(?,?,?,?)
		 ON CONFLICT(user_id, server) DO UPDATE SET blob=excluded.blob, updated_at=excluded.updated_at`,
		userID, server, blob, time.Now().Unix())
	return err
}

// GetClient returns the registered client blob.
func (s *Store) GetClient(ctx context.Context, userID, server string) ([]byte, error) {
	var b []byte
	err := s.control.QueryRowContext(ctx,
		`SELECT blob FROM connector_clients WHERE user_id = ? AND server = ?`, userID, server).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, connectors.ErrNotFound
	}
	return b, err
}

// AddAudit appends a connector call to the audit trail.
func (s *Store) AddAudit(ctx context.Context, e connectors.AuditEntry) error {
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO connector_audit(user_id, connector_id, tool, task_id, at) VALUES(?,?,?,?,?)`,
		e.UserID, e.ConnectorID, e.Tool, e.TaskID, at.Unix())
	return err
}
