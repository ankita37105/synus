package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
)

const nodeCols = `id, user_id, name, host, port, status, host_fingerprint, pubkey, agent_version,
	cpu_pct, mem_used_mb, mem_total_mb, disk_used_gb, disk_total_gb, last_seen, created_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanNode(r rowScanner) (contracts.Node, error) {
	var (
		n        contracts.Node
		seen, cr int64
	)
	err := r.Scan(&n.ID, &n.UserID, &n.Name, &n.Host, &n.Port, &n.Status, &n.HostFingerprint,
		&n.PubKey, &n.AgentVersion, &n.Resources.CPUPct, &n.Resources.MemUsedMB,
		&n.Resources.MemTotalMB, &n.Resources.DiskUsedGB, &n.Resources.DiskTotalGB, &seen, &cr)
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Node{}, ErrNotFound
	}
	if err != nil {
		return contracts.Node{}, err
	}
	if seen > 0 {
		n.LastSeen = time.Unix(seen, 0).UTC()
	}
	n.CreatedAt = time.Unix(cr, 0).UTC()
	return n, nil
}

// CreateNode inserts a node.
func (s *Store) CreateNode(ctx context.Context, n contracts.Node) (contracts.Node, error) {
	if err := validateUserID(n.UserID); err != nil {
		return contracts.Node{}, err
	}
	if n.ID == "" {
		n.ID = newID()
	}
	if n.Port == 0 {
		n.Port = 22
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now().UTC()
	}
	n.CreatedAt = n.CreatedAt.Truncate(time.Second)
	var seen int64
	if !n.LastSeen.IsZero() {
		seen = n.LastSeen.Unix()
	}
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO nodes(`+nodeCols+`, token_hash) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'')`,
		n.ID, n.UserID, n.Name, n.Host, n.Port, n.Status, n.HostFingerprint, n.PubKey, n.AgentVersion,
		n.Resources.CPUPct, n.Resources.MemUsedMB, n.Resources.MemTotalMB,
		n.Resources.DiskUsedGB, n.Resources.DiskTotalGB, seen, n.CreatedAt.Unix())
	if err != nil {
		return contracts.Node{}, fmt.Errorf("store: insert node: %w", err)
	}
	return n, nil
}

// GetNode returns the user's node.
func (s *Store) GetNode(ctx context.Context, userID, nodeID string) (contracts.Node, error) {
	return scanNode(s.control.QueryRowContext(ctx,
		`SELECT `+nodeCols+` FROM nodes WHERE id = ? AND user_id = ?`, nodeID, userID))
}

// ListNodes returns the user's nodes, oldest first.
func (s *Store) ListNodes(ctx context.Context, userID string) ([]contracts.Node, error) {
	rows, err := s.control.QueryContext(ctx,
		`SELECT `+nodeCols+` FROM nodes WHERE user_id = ? ORDER BY created_at ASC, rowid ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list nodes: %w", err)
	}
	defer rows.Close()
	var out []contracts.Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// UpdateNode applies the patch's non-nil fields.
func (s *Store) UpdateNode(ctx context.Context, userID, nodeID string, p contracts.NodePatch) (contracts.Node, error) {
	var sets []string
	var args []any
	add := func(col string, v any) {
		sets = append(sets, col+" = ?")
		args = append(args, v)
	}
	if p.Name != nil {
		add("name", *p.Name)
	}
	if p.Host != nil {
		add("host", *p.Host)
	}
	if p.Port != nil {
		add("port", *p.Port)
	}
	if p.Status != nil {
		add("status", *p.Status)
	}
	if p.HostFingerprint != nil {
		add("host_fingerprint", *p.HostFingerprint)
	}
	if p.AgentVersion != nil {
		add("agent_version", *p.AgentVersion)
	}
	if p.Resources != nil {
		add("cpu_pct", p.Resources.CPUPct)
		add("mem_used_mb", p.Resources.MemUsedMB)
		add("mem_total_mb", p.Resources.MemTotalMB)
		add("disk_used_gb", p.Resources.DiskUsedGB)
		add("disk_total_gb", p.Resources.DiskTotalGB)
	}
	if p.LastSeen != nil {
		add("last_seen", p.LastSeen.Unix())
	}
	if len(sets) > 0 {
		args = append(args, nodeID, userID)
		res, err := s.control.ExecContext(ctx,
			`UPDATE nodes SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...)
		if err != nil {
			return contracts.Node{}, fmt.Errorf("store: update node: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return contracts.Node{}, ErrNotFound
		}
	}
	return s.GetNode(ctx, userID, nodeID)
}

// DeleteNode removes the node (join tokens, per-node secret rows and
// schedules cascade).
func (s *Store) DeleteNode(ctx context.Context, userID, nodeID string) error {
	res, err := s.control.ExecContext(ctx, `DELETE FROM nodes WHERE id = ? AND user_id = ?`, nodeID, userID)
	if err != nil {
		return fmt.Errorf("store: delete node: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	// Projects pinned to the removed server go back to Auto.
	_, _ = s.control.ExecContext(ctx, `UPDATE projects SET node_id = '' WHERE user_id = ? AND node_id = ?`, userID, nodeID)
	s.checkpointControl(ctx) // the node's pending sealed ciphertext went with it
	return nil
}

// CreateJoinToken stores a join token hash for the user's node.
func (s *Store) CreateJoinToken(ctx context.Context, userID, nodeID, tokenHash string, expiresAt time.Time) error {
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id = ? AND user_id = ?`, nodeID, userID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	// One live token per node: a new one invalidates older unused ones.
	if _, err := tx.ExecContext(ctx, `DELETE FROM join_tokens WHERE node_id = ? AND used_at = 0`, nodeID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO join_tokens(token_hash, node_id, user_id, expires_at, used_at) VALUES(?,?,?,?,0)`,
		tokenHash, nodeID, userID, expiresAt.Unix()); err != nil {
		return fmt.Errorf("store: insert join token: %w", err)
	}
	return tx.Commit()
}

// RedeemJoinToken atomically consumes a valid join token and registers the node.
func (s *Store) RedeemJoinToken(ctx context.Context, joinTokenHash string, now time.Time, reg contracts.NodeRegistration) (contracts.Node, error) {
	tx, err := s.control.BeginTx(ctx, nil)
	if err != nil {
		return contracts.Node{}, err
	}
	defer tx.Rollback()
	// The conditional UPDATE is the single-use gate.
	res, err := tx.ExecContext(ctx,
		`UPDATE join_tokens SET used_at = ? WHERE token_hash = ? AND used_at = 0 AND expires_at > ?`,
		now.Unix(), joinTokenHash, now.Unix())
	if err != nil {
		return contracts.Node{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Node{}, contracts.ErrTokenInvalid
	}
	var nodeID string
	if err := tx.QueryRowContext(ctx, `SELECT node_id FROM join_tokens WHERE token_hash = ?`, joinTokenHash).Scan(&nodeID); err != nil {
		return contracts.Node{}, err
	}
	// The node key is immutable: a node that already has one can only re-register
	// with the same key (a different key means a NEW node).
	var curKey string
	if err := tx.QueryRowContext(ctx, `SELECT pubkey FROM nodes WHERE id = ?`, nodeID).Scan(&curKey); err != nil {
		return contracts.Node{}, err
	}
	if curKey != "" && curKey != reg.PubKey {
		return contracts.Node{}, contracts.ErrTokenInvalid
	}
	if curKey == "" {
		// A node without a key cannot hold usable ciphertext: drop rows sealed to
		// nothing, queueing a delete for any that were delivered.
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO secret_deletes(node_id, secret_id, created_at)
			 SELECT node_id, secret_id, ? FROM secret_nodes WHERE node_id = ? AND state <> 'pending'`,
			now.Unix(), nodeID); err != nil {
			return contracts.Node{}, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM secret_nodes WHERE node_id = ?`, nodeID); err != nil {
			return contracts.Node{}, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE nodes SET token_hash = ?, pubkey = ?, agent_version = ?,
		   host = CASE WHEN host = '' THEN ? ELSE host END, last_seen = ?
		 WHERE id = ?`,
		reg.NodeTokenHash, reg.PubKey, reg.AgentVersion, reg.Hostname, now.Unix(), nodeID); err != nil {
		return contracts.Node{}, fmt.Errorf("store: register node: %w", err)
	}
	n, err := scanNode(tx.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id = ?`, nodeID))
	if err != nil {
		return contracts.Node{}, err
	}

	if err := tx.Commit(); err != nil {
		return contracts.Node{}, err
	}
	return n, nil
}

// NodeByTokenHash looks a node up by the hash of its node token.
func (s *Store) NodeByTokenHash(ctx context.Context, tokenHash string) (contracts.Node, error) {
	if tokenHash == "" {
		return contracts.Node{}, ErrNotFound
	}
	return scanNode(s.control.QueryRowContext(ctx,
		`SELECT `+nodeCols+` FROM nodes WHERE token_hash = ?`, tokenHash))
}

// HasRegisteredNode reports whether any of the user's nodes ever registered.
func (s *Store) HasRegisteredNode(ctx context.Context, userID string) (bool, error) {
	var one int
	err := s.control.QueryRowContext(ctx,
		`SELECT 1 FROM nodes WHERE user_id = ? AND pubkey != '' LIMIT 1`, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// MarkAllNodesOffline resets stale online/updating nodes after a restart.
func (s *Store) MarkAllNodesOffline(ctx context.Context) error {
	_, err := s.control.ExecContext(ctx,
		`UPDATE nodes SET status = 'offline' WHERE status IN ('online','updating')`)
	return err
}

// JoinTokenValid reports whether a join token is unused and unexpired.
func (s *Store) JoinTokenValid(ctx context.Context, joinTokenHash string, now time.Time) (bool, error) {
	var one int
	err := s.control.QueryRowContext(ctx,
		`SELECT 1 FROM join_tokens WHERE token_hash = ? AND used_at = 0 AND expires_at > ?`,
		joinTokenHash, now.Unix()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// MarkStaleNodesOffline flips nodes still marked online/updating whose last_seen
// is older than before (or never set) to offline and returns how many changed.
// It is platform-wide housekeeping run by the hub's periodic job.
func (s *Store) MarkStaleNodesOffline(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.control.ExecContext(ctx,
		`UPDATE nodes SET status = 'offline'
		 WHERE status IN ('online','updating') AND last_seen < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeExpiredJoinTokens deletes join tokens (used or not) that expired before
// the given time and returns how many were removed.
func (s *Store) PurgeExpiredJoinTokens(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.control.ExecContext(ctx,
		`DELETE FROM join_tokens WHERE expires_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
