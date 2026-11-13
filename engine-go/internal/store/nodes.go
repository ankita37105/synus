package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
)

const nodeCols = `id, user_id, name, host, port, status, host_fingerprint, pubkey, agent_version,
	cpu_pct, mem_used_mb, mem_total_mb, disk_used_gb, disk_total_gb, last_seen, created_at,
	install_phase, install_error, install_log_tail, install_at, install_opts, link_version,
	update_failed, agent_ok, os, arch, caps`

// migrateNodes adds the v3.3 install/health columns to an older control.db.
func migrateNodes(db *sql.DB) error {
	for _, c := range [][2]string{
		{"install_phase", "TEXT NOT NULL DEFAULT ''"},
		{"install_error", "TEXT NOT NULL DEFAULT ''"},
		{"install_log_tail", "TEXT NOT NULL DEFAULT ''"},
		{"install_at", "INTEGER NOT NULL DEFAULT 0"},
		{"install_opts", "TEXT NOT NULL DEFAULT '{}'"},
		{"link_version", "TEXT NOT NULL DEFAULT ''"},
		{"update_failed", "TEXT NOT NULL DEFAULT '{}'"},
		{"agent_ok", "INTEGER"}, // NULL = not reported
		{"os", "TEXT NOT NULL DEFAULT ''"},
		{"arch", "TEXT NOT NULL DEFAULT ''"},
		{"caps", "TEXT NOT NULL DEFAULT '[]'"},
	} {
		if err := ensureColumn(db, "nodes", c[0], c[1]); err != nil {
			return err
		}
	}
	_, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_nodes_status ON nodes(status)`)
	return err
}

type rowScanner interface{ Scan(dest ...any) error }

func scanNode(r rowScanner) (contracts.Node, error) {
	var (
		n                  contracts.Node
		seen, cr, inst     int64
		opts, failed, caps string
		agentOK            sql.NullBool
	)
	err := r.Scan(&n.ID, &n.UserID, &n.Name, &n.Host, &n.Port, &n.Status, &n.HostFingerprint,
		&n.PubKey, &n.AgentVersion, &n.Resources.CPUPct, &n.Resources.MemUsedMB,
		&n.Resources.MemTotalMB, &n.Resources.DiskUsedGB, &n.Resources.DiskTotalGB, &seen, &cr,
		&n.InstallPhase, &n.InstallError, &n.InstallLogTail, &inst, &opts, &n.LinkVersion,
		&failed, &agentOK, &n.OS, &n.Arch, &caps)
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
	if inst > 0 {
		n.InstallAt = time.Unix(inst, 0).UTC()
	}
	decodeNodeJSON(&n, opts, failed, caps)
	if agentOK.Valid {
		v := agentOK.Bool
		n.AgentOK = &v
	}
	return n, nil
}

// decodeNodeJSON fills the JSON-encoded node columns; bad JSON reads as empty.
func decodeNodeJSON(n *contracts.Node, opts, failed, caps string) {
	_ = json.Unmarshal([]byte(opts), &n.InstallOpts)
	var f map[string]string
	if json.Unmarshal([]byte(failed), &f) == nil && len(f) > 0 {
		n.UpdateFailed = f
	}
	var c []string
	if json.Unmarshal([]byte(caps), &c) == nil && len(c) > 0 {
		n.Caps = c
	}
}

func jsonText(v any, empty string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return empty
	}
	return string(b)
}

// tailBytes keeps the last max bytes of s (cut at a UTF-8 boundary).
func tailBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	for i := 0; i < len(s) && i < 4; i++ {
		if utf8.RuneStart(s[i]) {
			return s[i:]
		}
	}
	return s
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
	var inst int64
	if !n.InstallAt.IsZero() {
		inst = n.InstallAt.Unix()
	}
	var agentOK any
	if n.AgentOK != nil {
		agentOK = *n.AgentOK
	}
	n.InstallLogTail = tailBytes(n.InstallLogTail, contracts.MaxInstallLogTail)
	_, err := s.control.ExecContext(ctx,
		`INSERT INTO nodes(`+nodeCols+`, token_hash) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'')`,
		n.ID, n.UserID, n.Name, n.Host, n.Port, n.Status, n.HostFingerprint, n.PubKey, n.AgentVersion,
		n.Resources.CPUPct, n.Resources.MemUsedMB, n.Resources.MemTotalMB,
		n.Resources.DiskUsedGB, n.Resources.DiskTotalGB, seen, n.CreatedAt.Unix(),
		n.InstallPhase, n.InstallError, n.InstallLogTail, inst, jsonText(n.InstallOpts, "{}"), n.LinkVersion,
		jsonText(n.UpdateFailed, "{}"), agentOK, n.OS, n.Arch, jsonText(n.Caps, "[]"))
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
	if p.InstallPhase != nil {
		add("install_phase", *p.InstallPhase)
	}
	if p.InstallError != nil {
		add("install_error", *p.InstallError)
	}
	if p.InstallLogTail != nil {
		add("install_log_tail", tailBytes(*p.InstallLogTail, contracts.MaxInstallLogTail))
	}
	if p.InstallAt != nil {
		var v int64
		if !p.InstallAt.IsZero() {
			v = p.InstallAt.Unix()
		}
		add("install_at", v)
	}
	if p.InstallOpts != nil {
		add("install_opts", jsonText(*p.InstallOpts, "{}"))
	}
	if p.LinkVersion != nil {
		add("link_version", *p.LinkVersion)
	}
	if p.UpdateFailed != nil {
		add("update_failed", jsonText(*p.UpdateFailed, "{}"))
	}
	if p.AgentOK != nil {
		add("agent_ok", *p.AgentOK)
	}
	if p.OS != nil {
		add("os", *p.OS)
	}
	if p.Arch != nil {
		add("arch", *p.Arch)
	}
	if p.Caps != nil {
		add("caps", jsonText(*p.Caps, "[]"))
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

// MarkStaleInstalls fails installs that stopped reporting (see contracts.NodeStore).
func (s *Store) MarkStaleInstalls(ctx context.Context, before time.Time, code string) ([]contracts.Node, error) {
	rows, err := s.control.QueryContext(ctx,
		`UPDATE nodes SET status = 'error',
		   install_error = CASE WHEN install_error = '' THEN ? ELSE install_error END
		 WHERE status IN ('installing','pending_host_confirm')
		   AND MAX(created_at, install_at) < ?
		 RETURNING `+nodeCols, code, before.Unix())
	if err != nil {
		return nil, fmt.Errorf("store: mark stale installs: %w", err)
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

// SetInstallReport records an installer report (see contracts.NodeStore).
func (s *Store) SetInstallReport(ctx context.Context, userID, nodeID string, r contracts.InstallReport) (contracts.Node, error) {
	sets := []string{"install_at = ?"}
	args := []any{time.Now().UTC().Unix()}
	add := func(col, v string) {
		if v != "" {
			sets = append(sets, col+" = ?")
			args = append(args, v)
		}
	}
	add("install_phase", r.Phase)
	add("install_error", r.Error)
	add("install_log_tail", tailBytes(r.LogTail, contracts.MaxInstallLogTail))
	add("os", r.OS)
	add("arch", r.Arch)
	if r.Failed {
		if r.Error == "" {
			sets = append(sets, "install_error = CASE WHEN install_error = '' THEN 'install_failed' ELSE install_error END")
		}
		sets = append(sets, "status = CASE WHEN status IN ('installing','pending_host_confirm') THEN 'error' ELSE status END")
	}
	args = append(args, nodeID, userID)
	res, err := s.control.ExecContext(ctx,
		`UPDATE nodes SET `+strings.Join(sets, ", ")+` WHERE id = ? AND user_id = ?`, args...)
	if err != nil {
		return contracts.Node{}, fmt.Errorf("store: install report: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return contracts.Node{}, ErrNotFound
	}
	return s.GetNode(ctx, userID, nodeID)
}
