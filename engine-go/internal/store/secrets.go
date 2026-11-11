package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// querier is satisfied by *sql.DB and *sql.Tx.
type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func scanSecretRow(r rowScanner) (contracts.Secret, error) {
	var (
		sec    contracts.Secret
		meta   string
		cr, up int64
	)
	err := r.Scan(&sec.ID, &sec.UserID, &sec.Kind, &sec.Label, &meta, &cr, &up)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Secret{}, ErrNotFound
	}
	if err != nil {
		return contracts.Secret{}, err
	}
	sec.Meta = json.RawMessage(meta)
	sec.CreatedAt = time.Unix(cr, 0).UTC()
	sec.UpdatedAt = time.Unix(up, 0).UTC()
	return sec, nil
}

const secretCols = `id, user_id, kind, label, meta, created_at, updated_at`

// fillNodes loads acked/pending node ids for each secret (one query).
func fillNodes(ctx context.Context, q querier, userID string, secs []contracts.Secret) error {
	if len(secs) == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx,
		`SELECT sn.secret_id, sn.node_id, sn.state FROM secret_nodes sn
		 JOIN secrets s ON s.id = sn.secret_id WHERE s.user_id = ? ORDER BY sn.created_at, sn.rowid`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	idx := map[string]int{}
	for i := range secs {
		idx[secs[i].ID] = i
		secs[i].Nodes = []string{}
		secs[i].PendingNodes = []string{}
	}
	for rows.Next() {
		var sid, nid, state string
		if err := rows.Scan(&sid, &nid, &state); err != nil {
			return err
		}
		i, ok := idx[sid]
		if !ok {
			continue
		}
		switch state {
		case "acked":
			secs[i].Nodes = append(secs[i].Nodes, nid)
		case "pending":
			secs[i].PendingNodes = append(secs[i].PendingNodes, nid)
		}
	}
	return rows.Err()
}

// putSealed upserts pending blobs; every node must belong to userID.
func putSealed(ctx context.Context, tx *sql.Tx, userID, secretID string, sealed map[string]string, now time.Time) error {
	ids := make([]string, 0, len(sealed))
	for id := range sealed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, nodeID := range ids {
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id = ? AND user_id = ?`, nodeID, userID).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO secret_nodes(secret_id, node_id, state, sealed, error, created_at) VALUES(?,?,'pending',?,'',?)
			 ON CONFLICT(secret_id, node_id) DO UPDATE SET state='pending', sealed=excluded.sealed, error='', created_at=excluded.created_at`,
			secretID, nodeID, sealed[nodeID], now.Unix()); err != nil {
			return fmt.Errorf("store: put sealed: %w", err)
		}
	}
	return nil
}

// CreateSecret stores metadata and per-node pending ciphertext.
func (s *Store) CreateSecret(ctx context.Context, sec contracts.Secret, sealed map[string]string) (contracts.Secret, error) {
	if err := validateUserID(sec.UserID); err != nil {
		return contracts.Secret{}, err
	}
	if sec.ID == "" {
		sec.ID = newID()
	}
	now := time.Now().UTC().Truncate(time.Second)
	sec.CreatedAt, sec.UpdatedAt = now, now
	var taken int
	if err := s.control.QueryRowContext(ctx, `SELECT 1 FROM secrets WHERE id = ?`, sec.ID).Scan(&taken); err == nil {
		return contracts.Secret{}, contracts.ErrConflict
	} else if !errors.Is(err, sql.ErrNoRows) {
		return contracts.Secret{}, err
	}
	if len(sec.Meta) == 0 {
		sec.Meta = json.RawMessage("{}")
	}
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Secret{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO secrets(`+secretCols+`) VALUES(?,?,?,?,?,?,?)`,
		sec.ID, sec.UserID, sec.Kind, sec.Label, string(sec.Meta), now.Unix(), now.Unix()); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return contracts.Secret{}, contracts.ErrConflict
		}
		return contracts.Secret{}, fmt.Errorf("store: insert secret: %w", err)
	}
	// A re-used id supersedes a delete still queued for it, but only on the
	// caller's nodes that receive the new ciphertext (secret_deletes has no user
	// column: an unscoped delete would cancel another tenant's, or another of
	// the caller's nodes', pending removal of an old key).
	for nid := range sealed {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM secret_deletes WHERE secret_id = ? AND node_id = ? AND node_id IN (SELECT id FROM nodes WHERE user_id = ?)`,
			sec.ID, nid, sec.UserID); err != nil {
			return contracts.Secret{}, err
		}
	}
	if err := putSealed(ctx, tx, sec.UserID, sec.ID, sealed, now); err != nil {
		return contracts.Secret{}, err
	}
	list := []contracts.Secret{sec}
	if err := fillNodes(ctx, tx, sec.UserID, list); err != nil {
		return contracts.Secret{}, err
	}
	if err := tx.Commit(); err != nil {
		return contracts.Secret{}, err
	}
	return list[0], nil
}

// GetSecret returns one of the user's secrets.
func (s *Store) GetSecret(ctx context.Context, userID, secretID string) (contracts.Secret, error) {
	sec, err := scanSecretRow(s.control.QueryRowContext(ctx,
		`SELECT `+secretCols+` FROM secrets WHERE id = ? AND user_id = ?`, secretID, userID))
	if err != nil {
		return contracts.Secret{}, err
	}
	list := []contracts.Secret{sec}
	if err := fillNodes(ctx, s.control, userID, list); err != nil {
		return contracts.Secret{}, err
	}
	return list[0], nil
}

// ListSecrets returns the user's secrets, oldest first.
func (s *Store) ListSecrets(ctx context.Context, userID string) ([]contracts.Secret, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT `+secretCols+` FROM secrets WHERE user_id = ? ORDER BY created_at, rowid`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list secrets: %w", err)
	}
	var out []contracts.Secret
	for rows.Next() {
		sec, err := scanSecretRow(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, sec)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := fillNodes(ctx, s.control, userID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateSecret changes metadata and/or re-seals for some nodes.
func (s *Store) UpdateSecret(ctx context.Context, userID, secretID string, label *string, meta json.RawMessage, sealed map[string]string) (contracts.Secret, error) {
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Secret{}, err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM secrets WHERE id = ? AND user_id = ?`, secretID, userID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return contracts.Secret{}, ErrNotFound
		}
		return contracts.Secret{}, err
	}
	if label != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE secrets SET label = ? WHERE id = ?`, *label, secretID); err != nil {
			return contracts.Secret{}, err
		}
	}
	if len(meta) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE secrets SET meta = ? WHERE id = ?`, string(meta), secretID); err != nil {
			return contracts.Secret{}, err
		}
	}
	if err := putSealed(ctx, tx, userID, secretID, sealed, now); err != nil {
		return contracts.Secret{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE secrets SET updated_at = ? WHERE id = ?`, now.Unix(), secretID); err != nil {
		return contracts.Secret{}, err
	}
	sec, err := scanSecretRow(tx.QueryRowContext(ctx, `SELECT `+secretCols+` FROM secrets WHERE id = ?`, secretID))
	if err != nil {
		return contracts.Secret{}, err
	}
	list := []contracts.Secret{sec}
	if err := fillNodes(ctx, tx, userID, list); err != nil {
		return contracts.Secret{}, err
	}
	if err := tx.Commit(); err != nil {
		return contracts.Secret{}, err
	}
	return list[0], nil
}

// DeleteSecret removes the secret and returns the nodes that held it.
func (s *Store) DeleteSecret(ctx context.Context, userID, secretID string) ([]string, error) {
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM secrets WHERE id = ? AND user_id = ?`, secretID, userID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT node_id FROM secret_nodes WHERE secret_id = ?`, secretID)
	if err != nil {
		return nil, err
	}
	var nodes []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		nodes = append(nodes, id)
	}
	rows.Close()
	for _, nid := range nodes {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO secret_deletes(node_id, secret_id, created_at) VALUES(?,?,?)`,
			nid, secretID, time.Now().Unix()); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM secret_nodes WHERE secret_id = ?`, secretID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM secrets WHERE id = ?`, secretID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.checkpointControl(ctx)
	return nodes, nil
}

// PendingSecrets lists un-acked sealed blobs for a node.
func (s *Store) PendingSecrets(ctx context.Context, nodeID string) ([]contracts.PendingSecret, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT s.id, s.user_id, s.kind, s.label, s.meta, s.created_at, s.updated_at, sn.sealed
		 FROM secret_nodes sn JOIN secrets s ON s.id = sn.secret_id
		 WHERE sn.node_id = ? AND sn.state = 'pending' ORDER BY sn.created_at, sn.rowid`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []contracts.PendingSecret
	for rows.Next() {
		var (
			sec    contracts.Secret
			meta   string
			cr, up int64
			sealed string
		)
		if err := rows.Scan(&sec.ID, &sec.UserID, &sec.Kind, &sec.Label, &meta, &cr, &up, &sealed); err != nil {
			return nil, err
		}
		sec.Meta = json.RawMessage(meta)
		sec.CreatedAt = time.Unix(cr, 0).UTC()
		sec.UpdatedAt = time.Unix(up, 0).UTC()
		out = append(out, contracts.PendingSecret{Secret: sec, Sealed: sealed})
	}
	return out, rows.Err()
}

// AckSecret records the node's answer and deletes the ciphertext.
func (s *Store) AckSecret(ctx context.Context, userID, nodeID, secretID string, ok bool, errMsg string) error {
	state := "acked"
	if !ok {
		state = "error"
	} else {
		errMsg = ""
	}
	res, err := s.control.ExecContext(ctx,
		`UPDATE secret_nodes SET state = ?, sealed = '', error = ?
		 WHERE secret_id = ? AND node_id = ?
		   AND secret_id IN (SELECT id FROM secrets WHERE user_id = ?)
		   AND node_id IN (SELECT id FROM nodes WHERE user_id = ?)`,
		state, errMsg, secretID, nodeID, userID, userID)
	if err != nil {
		return fmt.Errorf("store: ack secret: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	// The ciphertext was blanked (secure_delete zeroes freed pages); fold the WAL
	// back into the main file so the old bytes do not linger in control.db-wal.
	s.checkpointControl(ctx)
	return nil
}

// checkpointControl folds the WAL into control.db (best effort) so that pages
// freed (and zeroed by secure_delete) by a delete of sealed ciphertext do not
// linger in control.db-wal.
func (s *Store) checkpointControl(ctx context.Context) {
	_, _ = s.control.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
}

// HasAckedModel reports whether any model secret is acked on some node.
func (s *Store) HasAckedModel(ctx context.Context, userID string) (bool, error) {
	var one int
	err := s.control.QueryRowContext(ctx,
		`SELECT 1 FROM secret_nodes sn JOIN secrets s ON s.id = sn.secret_id
		 WHERE s.user_id = ? AND s.kind = 'model' AND sn.state = 'acked' LIMIT 1`, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ModelSecretOnNode reports whether the model secret is acked on the node.
func (s *Store) ModelSecretOnNode(ctx context.Context, userID, secretID, nodeID string) (bool, error) {
	var one int
	err := s.control.QueryRowContext(ctx,
		`SELECT 1 FROM secret_nodes sn JOIN secrets s ON s.id = sn.secret_id
		 WHERE s.user_id = ? AND s.id = ? AND s.kind = 'model' AND sn.node_id = ? AND sn.state = 'acked'`,
		userID, secretID, nodeID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// FirstModelSecretOnNode returns the oldest acked model secret on the node.
func (s *Store) FirstModelSecretOnNode(ctx context.Context, userID, nodeID string) (contracts.Secret, error) {
	return scanSecretRow(s.control.QueryRowContext(ctx,
		`SELECT s.id, s.user_id, s.kind, s.label, s.meta, s.created_at, s.updated_at
		 FROM secret_nodes sn JOIN secrets s ON s.id = sn.secret_id
		 WHERE s.user_id = ? AND s.kind = 'model' AND sn.node_id = ? AND sn.state = 'acked'
		 ORDER BY s.created_at, s.rowid LIMIT 1`, userID, nodeID))
}

// PendingDeletes lists secret ids still to be deleted on the node.
func (s *Store) PendingDeletes(ctx context.Context, nodeID string) ([]string, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT secret_id FROM secret_deletes WHERE node_id = ? ORDER BY created_at, rowid`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AckDelete clears a pending delete.
func (s *Store) AckDelete(ctx context.Context, nodeID, secretID string) error {
	_, err := s.control.ExecContext(ctx, `DELETE FROM secret_deletes WHERE node_id = ? AND secret_id = ?`, nodeID, secretID)
	return err
}

// PutHubSecret upserts the envelope-encrypted blob of a hub-stored secret.
func (s *Store) PutHubSecret(ctx context.Context, userID, secretID string, blob []byte) error {
	res, err := s.control.ExecContext(ctx,
		`INSERT INTO secret_blobs(secret_id, user_id, blob, updated_at)
		 SELECT id, user_id, ?, ? FROM secrets WHERE id = ? AND user_id = ?
		 ON CONFLICT(secret_id) DO UPDATE SET blob = excluded.blob, updated_at = excluded.updated_at`,
		blob, time.Now().Unix(), secretID, userID)
	if err != nil {
		return fmt.Errorf("store: put hub secret: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetHubSecret returns the stored blob of a hub-stored secret.
func (s *Store) GetHubSecret(ctx context.Context, userID, secretID string) ([]byte, error) {
	var blob []byte
	err := s.control.QueryRowContext(ctx,
		`SELECT blob FROM secret_blobs WHERE secret_id = ? AND user_id = ?`, secretID, userID).Scan(&blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return blob, err
}
