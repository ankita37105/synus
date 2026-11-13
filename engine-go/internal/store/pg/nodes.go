package pg

import (
	"context"
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

const nodeCols = `id, user_id, name, host, port, status, host_fingerprint, pubkey, agent_version,
	cpu_pct, mem_used_mb, mem_total_mb, disk_used_gb, disk_total_gb, last_seen, created_at,
	install_phase, install_error, install_log_tail, install_at, install_opts, link_version,
	update_failed, agent_ok, os, arch, caps`

func scanNode(r pgx.Row) (contracts.Node, error) {
	var (
		n                  contracts.Node
		seen, inst         *time.Time
		cr                 time.Time
		opts, failed, caps string
	)
	err := r.Scan(&n.ID, &n.UserID, &n.Name, &n.Host, &n.Port, &n.Status, &n.HostFingerprint,
		&n.PubKey, &n.AgentVersion, &n.Resources.CPUPct, &n.Resources.MemUsedMB,
		&n.Resources.MemTotalMB, &n.Resources.DiskUsedGB, &n.Resources.DiskTotalGB, &seen, &cr,
		&n.InstallPhase, &n.InstallError, &n.InstallLogTail, &inst, &opts, &n.LinkVersion,
		&failed, &n.AgentOK, &n.OS, &n.Arch, &caps)
	if err != nil {
		return contracts.Node{}, mapErr("scan node", err)
	}
	n.LastSeen = utcOrZero(seen)
	n.CreatedAt = cr.UTC()
	n.InstallAt = utcOrZero(inst)
	_ = json.Unmarshal([]byte(opts), &n.InstallOpts)
	var f map[string]string
	if json.Unmarshal([]byte(failed), &f) == nil && len(f) > 0 {
		n.UpdateFailed = f
	}
	var c []string
	if json.Unmarshal([]byte(caps), &c) == nil && len(c) > 0 {
		n.Caps = c
	}
	return n, nil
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

// CreateNode inserts a node (ID generated when empty, port defaults to 22).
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
		n.CreatedAt = time.Now()
	}
	n.CreatedAt = n.CreatedAt.UTC().Truncate(time.Second)
	n.InstallLogTail = tailBytes(n.InstallLogTail, contracts.MaxInstallLogTail)
	_, err := s.pool.Exec(ctx,
		`INSERT INTO nodes(`+nodeCols+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,
		   $17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27)`,
		n.ID, n.UserID, n.Name, n.Host, n.Port, n.Status, n.HostFingerprint, n.PubKey, n.AgentVersion,
		n.Resources.CPUPct, n.Resources.MemUsedMB, n.Resources.MemTotalMB,
		n.Resources.DiskUsedGB, n.Resources.DiskTotalGB, nullTime(n.LastSeen), n.CreatedAt,
		n.InstallPhase, n.InstallError, n.InstallLogTail, nullTime(n.InstallAt), jsonText(n.InstallOpts, "{}"),
		n.LinkVersion, jsonText(n.UpdateFailed, "{}"), n.AgentOK, n.OS, n.Arch, jsonText(n.Caps, "[]"))
	if err != nil {
		return contracts.Node{}, mapErr("insert node", err)
	}
	return n, nil
}

// GetNode returns the user's node.
func (s *Store) GetNode(ctx context.Context, userID, nodeID string) (contracts.Node, error) {
	return scanNode(s.pool.QueryRow(ctx,
		`SELECT `+nodeCols+` FROM nodes WHERE id = $1 AND user_id = $2`, nodeID, userID))
}

// ListNodes returns the user's nodes, oldest first.
func (s *Store) ListNodes(ctx context.Context, userID string) ([]contracts.Node, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+nodeCols+` FROM nodes WHERE user_id = $1 ORDER BY created_at ASC, ord ASC`, userID)
	if err != nil {
		return nil, mapErr("list nodes", err)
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
	return out, mapErr("list nodes", rows.Err())
}

// UpdateNode applies the patch's non-nil fields.
func (s *Store) UpdateNode(ctx context.Context, userID, nodeID string, p contracts.NodePatch) (contracts.Node, error) {
	var sl setList
	if p.Name != nil {
		sl.add("name", *p.Name)
	}
	if p.Host != nil {
		sl.add("host", *p.Host)
	}
	if p.Port != nil {
		sl.add("port", *p.Port)
	}
	if p.Status != nil {
		sl.add("status", *p.Status)
	}
	if p.HostFingerprint != nil {
		sl.add("host_fingerprint", *p.HostFingerprint)
	}
	if p.AgentVersion != nil {
		sl.add("agent_version", *p.AgentVersion)
	}
	if p.Resources != nil {
		sl.add("cpu_pct", p.Resources.CPUPct)
		sl.add("mem_used_mb", p.Resources.MemUsedMB)
		sl.add("mem_total_mb", p.Resources.MemTotalMB)
		sl.add("disk_used_gb", p.Resources.DiskUsedGB)
		sl.add("disk_total_gb", p.Resources.DiskTotalGB)
	}
	if p.LastSeen != nil {
		sl.add("last_seen", nullTime(*p.LastSeen))
	}
	if p.InstallPhase != nil {
		sl.add("install_phase", *p.InstallPhase)
	}
	if p.InstallError != nil {
		sl.add("install_error", *p.InstallError)
	}
	if p.InstallLogTail != nil {
		sl.add("install_log_tail", tailBytes(*p.InstallLogTail, contracts.MaxInstallLogTail))
	}
	if p.InstallAt != nil {
		sl.add("install_at", nullTime(*p.InstallAt))
	}
	if p.InstallOpts != nil {
		sl.add("install_opts", jsonText(*p.InstallOpts, "{}"))
	}
	if p.LinkVersion != nil {
		sl.add("link_version", *p.LinkVersion)
	}
	if p.UpdateFailed != nil {
		sl.add("update_failed", jsonText(*p.UpdateFailed, "{}"))
	}
	if p.AgentOK != nil {
		sl.add("agent_ok", *p.AgentOK)
	}
	if p.OS != nil {
		sl.add("os", *p.OS)
	}
	if p.Arch != nil {
		sl.add("arch", *p.Arch)
	}
	if p.Caps != nil {
		sl.add("caps", jsonText(*p.Caps, "[]"))
	}
	if sl.empty() {
		return s.GetNode(ctx, userID, nodeID)
	}
	q, args := sl.update("nodes", []string{"id", "user_id"}, []any{nodeID, userID}, nodeCols)
	return scanNode(s.pool.QueryRow(ctx, q, args...))
}

// DeleteNode removes the node; tokens, per-node secret state (including any
// pending ciphertext) and mirrored schedules cascade.
func (s *Store) DeleteNode(ctx context.Context, userID, nodeID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM nodes WHERE id = $1 AND user_id = $2`, nodeID, userID)
	if err != nil {
		return mapErr("delete node", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	// Projects pinned to the removed server go back to Auto.
	_, _ = s.pool.Exec(ctx, `UPDATE projects SET node_id = '' WHERE user_id = $1 AND node_id = $2`, userID, nodeID)
	return nil
}

// CreateJoinToken stores a join token hash. One live token per node: a new one
// invalidates older unused ones.
func (s *Store) CreateJoinToken(ctx context.Context, userID, nodeID, tokenHash string, expiresAt time.Time) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx,
			`SELECT 1 FROM nodes WHERE id = $1 AND user_id = $2 FOR SHARE`, nodeID, userID).Scan(&one); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM join_tokens WHERE node_id = $1 AND user_id = $2 AND used_at IS NULL`, nodeID, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO join_tokens(token_hash, node_id, user_id, expires_at) VALUES($1,$2,$3,$4)`,
			tokenHash, nodeID, userID, expiresAt.UTC())
		return err
	})
	return mapErr("insert join token", err)
}

// RedeemJoinToken atomically consumes a valid join token (the single conditional
// UPDATE ... RETURNING is the single-use gate), registers the node and rotates
// its node token. Secrets sealed to the previous key are discarded.
func (s *Store) RedeemJoinToken(ctx context.Context, joinTokenHash string, now time.Time, reg contracts.NodeRegistration) (contracts.Node, error) {
	now = now.UTC()
	var node contracts.Node
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var nodeID, userID string
		if err := tx.QueryRow(ctx,
			`UPDATE join_tokens SET used_at = $2
			 WHERE token_hash = $1 AND used_at IS NULL AND expires_at > $2
			 RETURNING node_id, user_id`, joinTokenHash, now).Scan(&nodeID, &userID); err != nil {
			if err == pgx.ErrNoRows {
				return contracts.ErrTokenInvalid
			}
			return err
		}
		// The node key is immutable once set (same rule as the SQLite store): a
		// different key means a NEW node. Locking the row also serialises
		// concurrent redemptions.
		var curKey string
		if err := tx.QueryRow(ctx,
			`SELECT pubkey FROM nodes WHERE id = $1 AND user_id = $2 FOR UPDATE`, nodeID, userID).Scan(&curKey); err != nil {
			return err
		}
		if curKey != "" && curKey != reg.PubKey {
			return contracts.ErrTokenInvalid
		}
		n, err := scanNode(tx.QueryRow(ctx,
			`UPDATE nodes SET pubkey = $3, agent_version = $4,
			   host = CASE WHEN host = '' THEN $5 ELSE host END, last_seen = $6
			 WHERE id = $1 AND user_id = $2
			 RETURNING `+nodeCols, nodeID, userID, reg.PubKey, reg.AgentVersion, reg.Hostname, now))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO node_tokens(node_id, user_id, token_hash, created_at) VALUES($1,$2,$3,$4)
			 ON CONFLICT (node_id) DO UPDATE SET token_hash = EXCLUDED.token_hash, created_at = EXCLUDED.created_at`,
			nodeID, userID, reg.NodeTokenHash, now); err != nil {
			return err
		}
		// A re-registration with the SAME key keeps the node's secrets (they are
		// still sealed to it and may already sit in its vault). Only a node that
		// had no key yet can hold rows sealed to nothing; drop those, queueing a
		// delete for any that were delivered.
		if curKey == "" {
			if _, err := tx.Exec(ctx,
				`INSERT INTO secret_deletes(node_id, user_id, secret_id, created_at)
				 SELECT node_id, user_id, secret_id, now() FROM secret_nodes
				 WHERE node_id = $1 AND user_id = $2 AND state <> 'pending'
				 ON CONFLICT (node_id, secret_id) DO NOTHING`, nodeID, userID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM secret_nodes WHERE node_id = $1 AND user_id = $2`, nodeID, userID); err != nil {
				return err
			}
		}
		node = n
		return nil
	})
	if err != nil {
		return contracts.Node{}, mapErr("redeem join token", err)
	}
	return node, nil
}

// JoinTokenValid reports whether a join token is unused and unexpired (not consumed).
func (s *Store) JoinTokenValid(ctx context.Context, joinTokenHash string, now time.Time) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM join_tokens WHERE token_hash = $1 AND used_at IS NULL AND expires_at > $2)`,
		joinTokenHash, now.UTC()).Scan(&ok)
	return ok, mapErr("join token valid", err)
}

// NodeByTokenHash authenticates a node daemon by the sha256 of its node token.
func (s *Store) NodeByTokenHash(ctx context.Context, tokenHash string) (contracts.Node, error) {
	if tokenHash == "" {
		return contracts.Node{}, contracts.ErrNotFound
	}
	return scanNode(s.pool.QueryRow(ctx,
		`SELECT `+prefixCols("n", nodeCols)+`
		 FROM node_tokens t JOIN nodes n ON n.id = t.node_id AND n.user_id = t.user_id
		 WHERE t.token_hash = $1`, tokenHash))
}

// HasRegisteredNode reports whether any of the user's nodes ever registered.
func (s *Store) HasRegisteredNode(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM nodes WHERE user_id = $1 AND pubkey <> '')`, userID).Scan(&ok)
	return ok, mapErr("has registered node", err)
}

// MarkAllNodesOffline resets stale online/updating nodes after a restart. It is
// deliberately platform-wide (startup housekeeping, not a tenant request).
func (s *Store) MarkAllNodesOffline(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `UPDATE nodes SET status = 'offline' WHERE status IN ('online','updating')`)
	return mapErr("mark nodes offline", err)
}

// MarkStaleNodesOffline flips nodes still marked online/updating whose last_seen
// is older than before (or never set) to offline and returns how many changed.
// Platform-wide housekeeping for the periodic job.
func (s *Store) MarkStaleNodesOffline(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE nodes SET status = 'offline'
		 WHERE status IN ('online','updating') AND (last_seen IS NULL OR last_seen < $1)`, before)
	return tag.RowsAffected(), mapErr("mark stale nodes offline", err)
}

// PurgeExpiredJoinTokens deletes join tokens (used or not) that expired before
// the given time and returns how many were removed.
func (s *Store) PurgeExpiredJoinTokens(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM join_tokens WHERE expires_at < $1`, before)
	return tag.RowsAffected(), mapErr("purge join tokens", err)
}

// MarkStaleInstalls fails installs that stopped reporting (see contracts.NodeStore).
// Platform-wide housekeeping for the sweeper.
func (s *Store) MarkStaleInstalls(ctx context.Context, before time.Time, code string) ([]contracts.Node, error) {
	rows, err := s.pool.Query(ctx,
		`UPDATE nodes SET status = 'error',
		   install_error = CASE WHEN install_error = '' THEN $1 ELSE install_error END
		 WHERE status IN ('installing','pending_host_confirm')
		   AND GREATEST(created_at, COALESCE(install_at, created_at)) < $2
		 RETURNING `+nodeCols, code, before.UTC())
	if err != nil {
		return nil, mapErr("mark stale installs", err)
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
	return out, mapErr("mark stale installs", rows.Err())
}

// SetInstallReport records an installer report (see contracts.NodeStore).
func (s *Store) SetInstallReport(ctx context.Context, userID, nodeID string, r contracts.InstallReport) (contracts.Node, error) {
	var sl setList
	sl.add("install_at", time.Now().UTC())
	add := func(col, v string) {
		if v != "" {
			sl.add(col, v)
		}
	}
	add("install_phase", r.Phase)
	add("install_error", r.Error)
	add("install_log_tail", tailBytes(r.LogTail, contracts.MaxInstallLogTail))
	add("os", r.OS)
	add("arch", r.Arch)
	if r.Failed {
		if r.Error == "" {
			sl.sets = append(sl.sets, "install_error = CASE WHEN install_error = '' THEN 'install_failed' ELSE install_error END")
		}
		sl.sets = append(sl.sets, "status = CASE WHEN status IN ('installing','pending_host_confirm') THEN 'error' ELSE status END")
	}
	q, args := sl.update("nodes", []string{"id", "user_id"}, []any{nodeID, userID}, nodeCols)
	return scanNode(s.pool.QueryRow(ctx, q, args...))
}
