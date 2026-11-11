package pg

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/synus/hub/internal/contracts"
)

const secretCols = `id, user_id, kind, label, meta, created_at, updated_at`

func scanSecret(r pgx.Row) (contracts.Secret, error) {
	var (
		sec    contracts.Secret
		meta   []byte
		cr, up time.Time
	)
	if err := r.Scan(&sec.ID, &sec.UserID, &sec.Kind, &sec.Label, &meta, &cr, &up); err != nil {
		return contracts.Secret{}, mapErr("scan secret", err)
	}
	sec.Meta = json.RawMessage(meta)
	sec.CreatedAt, sec.UpdatedAt = cr.UTC(), up.UTC()
	return sec, nil
}

// fillNodes loads acked/pending node ids for each secret with one query.
func fillNodes(ctx context.Context, q dbtx, userID string, secs []contracts.Secret) error {
	if len(secs) == 0 {
		return nil
	}
	idx := make(map[string]int, len(secs))
	for i := range secs {
		idx[secs[i].ID] = i
		secs[i].Nodes = []string{}
		secs[i].PendingNodes = []string{}
	}
	rows, err := q.Query(ctx,
		`SELECT secret_id, node_id, state FROM secret_nodes WHERE user_id = $1 ORDER BY created_at, ord`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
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

// putSealed upserts the pending delivery row and its ciphertext for each node;
// every node must belong to userID (else ErrNotFound).
func putSealed(ctx context.Context, tx pgx.Tx, userID, secretID string, sealed map[string]string, now time.Time) error {
	ids := make([]string, 0, len(sealed))
	for id := range sealed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, nodeID := range ids {
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM nodes WHERE id = $1 AND user_id = $2`, nodeID, userID).Scan(&one); err != nil {
			return err // ErrNoRows -> ErrNotFound via mapErr
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO secret_nodes(secret_id, node_id, user_id, state, error, created_at) VALUES($1,$2,$3,'pending','',$4)
			 ON CONFLICT (secret_id, node_id) DO UPDATE SET state = 'pending', error = '', created_at = EXCLUDED.created_at`,
			secretID, nodeID, userID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO secret_sealed(secret_id, node_id, sealed, created_at) VALUES($1,$2,$3,$4)
			 ON CONFLICT (secret_id, node_id) DO UPDATE SET sealed = EXCLUDED.sealed, created_at = EXCLUDED.created_at`,
			secretID, nodeID, sealed[nodeID], now); err != nil {
			return err
		}
	}
	return nil
}

// metaArg maps empty meta to NULL (keep) and otherwise passes the JSON text.
func metaArg(meta json.RawMessage) any {
	if len(meta) == 0 {
		return nil
	}
	return string(meta)
}

// CreateSecret stores metadata plus one pending sealed blob per node id.
func (s *Store) CreateSecret(ctx context.Context, sec contracts.Secret, sealed map[string]string) (contracts.Secret, error) {
	if err := validateUserID(sec.UserID); err != nil {
		return contracts.Secret{}, err
	}
	if sec.ID == "" {
		sec.ID = newID()
	}
	now := nowSec()
	sec.CreatedAt, sec.UpdatedAt = now, now
	if len(sec.Meta) == 0 {
		sec.Meta = json.RawMessage("{}")
	}
	var out contracts.Secret
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO secrets(`+secretCols+`) VALUES($1,$2,$3,$4,$5::text::jsonb,$6,$6)`,
			sec.ID, sec.UserID, sec.Kind, sec.Label, string(sec.Meta), now); err != nil {
			return err
		}
		// A re-used id supersedes a delete still queued for it, but only on the
		// nodes that receive the new ciphertext: other nodes still hold the old
		// (revoked) key and must still be told to remove it.
		sealedNodes := make([]string, 0, len(sealed))
		for nid := range sealed {
			sealedNodes = append(sealedNodes, nid)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM secret_deletes WHERE secret_id = $1 AND user_id = $2 AND node_id = ANY($3)`, sec.ID, sec.UserID, sealedNodes); err != nil {
			return err
		}
		if err := putSealed(ctx, tx, sec.UserID, sec.ID, sealed, now); err != nil {
			return err
		}
		got, err := scanSecret(tx.QueryRow(ctx,
			`SELECT `+secretCols+` FROM secrets WHERE id = $1 AND user_id = $2`, sec.ID, sec.UserID))
		if err != nil {
			return err
		}
		list := []contracts.Secret{got}
		if err := fillNodes(ctx, tx, sec.UserID, list); err != nil {
			return err
		}
		out = list[0]
		return nil
	})
	if err != nil {
		return contracts.Secret{}, mapErr("create secret", err)
	}
	return out, nil
}

// GetSecret returns one of the user's secrets.
func (s *Store) GetSecret(ctx context.Context, userID, secretID string) (contracts.Secret, error) {
	sec, err := scanSecret(s.pool.QueryRow(ctx,
		`SELECT `+secretCols+` FROM secrets WHERE id = $1 AND user_id = $2`, secretID, userID))
	if err != nil {
		return contracts.Secret{}, err
	}
	list := []contracts.Secret{sec}
	if err := fillNodes(ctx, s.pool, userID, list); err != nil {
		return contracts.Secret{}, mapErr("get secret", err)
	}
	return list[0], nil
}

// ListSecrets returns the user's secrets, oldest first.
func (s *Store) ListSecrets(ctx context.Context, userID string) ([]contracts.Secret, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+secretCols+` FROM secrets WHERE user_id = $1 ORDER BY created_at, ord`, userID)
	if err != nil {
		return nil, mapErr("list secrets", err)
	}
	var out []contracts.Secret
	for rows.Next() {
		sec, err := scanSecret(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, sec)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, mapErr("list secrets", err)
	}
	if err := fillNodes(ctx, s.pool, userID, out); err != nil {
		return nil, mapErr("list secrets", err)
	}
	return out, nil
}

// UpdateSecret changes label/meta (nil/empty = keep) and re-seals for the given
// nodes (marking them pending again).
func (s *Store) UpdateSecret(ctx context.Context, userID, secretID string, label *string, meta json.RawMessage, sealed map[string]string) (contracts.Secret, error) {
	now := nowSec()
	var out contracts.Secret
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// Locks the row and doubles as the tenant/existence check.
		sec, err := scanSecret(tx.QueryRow(ctx,
			`UPDATE secrets SET label = COALESCE($3::text, label), meta = COALESCE($4::text::jsonb, meta), updated_at = $5
			 WHERE id = $1 AND user_id = $2 RETURNING `+secretCols, secretID, userID, label, metaArg(meta), now))
		if err != nil {
			return err
		}
		if err := putSealed(ctx, tx, userID, secretID, sealed, now); err != nil {
			return err
		}
		list := []contracts.Secret{sec}
		if err := fillNodes(ctx, tx, userID, list); err != nil {
			return err
		}
		out = list[0]
		return nil
	})
	if err != nil {
		return contracts.Secret{}, mapErr("update secret", err)
	}
	return out, nil
}

// DeleteSecret removes the secret (delivery rows and ciphertext cascade),
// queues a pending delete for every node that had or was waiting for it, and
// returns those node ids.
func (s *Store) DeleteSecret(ctx context.Context, userID, secretID string) ([]string, error) {
	var nodes []string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx,
			`SELECT 1 FROM secrets WHERE id = $1 AND user_id = $2 FOR UPDATE`, secretID, userID).Scan(&one); err != nil {
			return err
		}
		rows, err := tx.Query(ctx,
			`SELECT node_id FROM secret_nodes WHERE secret_id = $1 AND user_id = $2 ORDER BY created_at, ord`, secretID, userID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			nodes = append(nodes, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, nid := range nodes {
			if _, err := tx.Exec(ctx,
				`INSERT INTO secret_deletes(node_id, user_id, secret_id, created_at) VALUES($1,$2,$3,$4)
				 ON CONFLICT (node_id, secret_id) DO UPDATE SET created_at = EXCLUDED.created_at`,
				nid, userID, secretID, nowSec()); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM secrets WHERE id = $1 AND user_id = $2`, secretID, userID)
		return err
	})
	if err != nil {
		return nil, mapErr("delete secret", err)
	}
	return nodes, nil
}

// PendingSecrets lists un-acked sealed blobs for a node, oldest first. The node
// is authenticated upstream by its token; the join on user_id guarantees a blob
// is only ever returned together with the secret of the node's own tenant.
func (s *Store) PendingSecrets(ctx context.Context, nodeID string) ([]contracts.PendingSecret, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT s.id, s.user_id, s.kind, s.label, s.meta, s.created_at, s.updated_at, ss.sealed
		 FROM secret_nodes sn
		 JOIN secrets s        ON s.id = sn.secret_id AND s.user_id = sn.user_id
		 JOIN secret_sealed ss ON ss.secret_id = sn.secret_id AND ss.node_id = sn.node_id
		 WHERE sn.node_id = $1 AND sn.state = 'pending'
		 ORDER BY sn.created_at, sn.ord`, nodeID)
	if err != nil {
		return nil, mapErr("pending secrets", err)
	}
	defer rows.Close()
	var out []contracts.PendingSecret
	for rows.Next() {
		var (
			sec    contracts.Secret
			meta   []byte
			cr, up time.Time
			sealed string
		)
		if err := rows.Scan(&sec.ID, &sec.UserID, &sec.Kind, &sec.Label, &meta, &cr, &up, &sealed); err != nil {
			return nil, mapErr("scan pending secret", err)
		}
		sec.Meta = json.RawMessage(meta)
		sec.CreatedAt, sec.UpdatedAt = cr.UTC(), up.UTC()
		out = append(out, contracts.PendingSecret{Secret: sec, Sealed: sealed})
	}
	return out, mapErr("pending secrets", rows.Err())
}

// AckSecret records the node's answer and ALWAYS deletes the ciphertext row.
func (s *Store) AckSecret(ctx context.Context, userID, nodeID, secretID string, ok bool, errMsg string) error {
	state := "acked"
	if !ok {
		state = "error"
	} else {
		errMsg = ""
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var one int
		if err := tx.QueryRow(ctx,
			`UPDATE secret_nodes SET state = $4, error = $5
			 WHERE secret_id = $1 AND node_id = $2 AND user_id = $3 RETURNING 1`,
			secretID, nodeID, userID, state, errMsg).Scan(&one); err != nil {
			return err // ErrNoRows -> ErrNotFound
		}
		_, err := tx.Exec(ctx, `DELETE FROM secret_sealed WHERE secret_id = $1 AND node_id = $2`, secretID, nodeID)
		return err
	})
	return mapErr("ack secret", err)
}

// HasAckedModel reports whether any model secret is acked on some node.
func (s *Store) HasAckedModel(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM secret_nodes sn JOIN secrets s ON s.id = sn.secret_id AND s.user_id = sn.user_id
		 WHERE sn.user_id = $1 AND s.kind = 'model' AND sn.state = 'acked')`, userID).Scan(&ok)
	return ok, mapErr("has acked model", err)
}

// ModelSecretOnNode reports whether the model secret is acked on the node.
func (s *Store) ModelSecretOnNode(ctx context.Context, userID, secretID, nodeID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM secret_nodes sn JOIN secrets s ON s.id = sn.secret_id AND s.user_id = sn.user_id
		 WHERE sn.user_id = $1 AND s.id = $2 AND s.kind = 'model' AND sn.node_id = $3 AND sn.state = 'acked')`,
		userID, secretID, nodeID).Scan(&ok)
	return ok, mapErr("model secret on node", err)
}

// FirstModelSecretOnNode returns the oldest acked model secret on the node.
func (s *Store) FirstModelSecretOnNode(ctx context.Context, userID, nodeID string) (contracts.Secret, error) {
	return scanSecret(s.pool.QueryRow(ctx,
		`SELECT `+prefixCols("s", secretCols)+`
		 FROM secret_nodes sn JOIN secrets s ON s.id = sn.secret_id AND s.user_id = sn.user_id
		 WHERE sn.user_id = $1 AND s.kind = 'model' AND sn.node_id = $2 AND sn.state = 'acked'
		 ORDER BY s.created_at, s.ord LIMIT 1`, userID, nodeID))
}

// PendingDeletes lists secret ids whose delete_secret the node has not acked.
func (s *Store) PendingDeletes(ctx context.Context, nodeID string) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT secret_id FROM secret_deletes WHERE node_id = $1 ORDER BY created_at, ord`, nodeID)
	if err != nil {
		return nil, mapErr("pending deletes", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr("scan pending delete", err)
		}
		out = append(out, id)
	}
	return out, mapErr("pending deletes", rows.Err())
}

// AckDelete clears one pending delete (idempotent).
func (s *Store) AckDelete(ctx context.Context, nodeID, secretID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM secret_deletes WHERE node_id = $1 AND secret_id = $2`, nodeID, secretID)
	return mapErr("ack delete", err)
}

// PutHubSecret upserts the envelope-encrypted blob of a hub-stored secret.
func (s *Store) PutHubSecret(ctx context.Context, userID, secretID string, blob []byte) error {
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO secret_blobs(secret_id, user_id, blob)
		 SELECT id, user_id, $3 FROM secrets WHERE id = $1 AND user_id = $2
		 ON CONFLICT (secret_id) DO UPDATE SET blob = EXCLUDED.blob, updated_at = now()`,
		secretID, userID, blob)
	if err != nil {
		return mapErr("put hub secret", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrNotFound
	}
	return nil
}

// GetHubSecret returns the stored blob of a hub-stored secret.
func (s *Store) GetHubSecret(ctx context.Context, userID, secretID string) ([]byte, error) {
	var blob []byte
	err := s.pool.QueryRow(ctx,
		`SELECT blob FROM secret_blobs WHERE secret_id = $1 AND user_id = $2`, secretID, userID).Scan(&blob)
	if err != nil {
		return nil, mapErr("get hub secret", err)
	}
	return blob, nil
}
