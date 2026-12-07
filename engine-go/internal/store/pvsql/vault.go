package pvsql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/synus/hub/internal/contracts"
)

// ---- state ----

const stateCols = `lock_state, lock_reason, UNIX(locked_at), strict, sign_pub, inbox_pub, roster, roster_sig, roster_ts, UNIX(created_at), UNIX(updated_at)`

func (x *X) PVGetState(ctx context.Context, userID string) (contracts.PVState, error) {
	var s contracts.PVState
	s.UserID = userID
	err := x.row(ctx, x.db, `SELECT `+stateCols+` FROM pv_state WHERE user_id = ?`, userID).Scan(
		&s.LockState, &s.LockReason, &s.LockedAt, &s.Strict, &s.SignPub, &s.InboxPub,
		&s.Roster, &s.RosterSig, &s.RosterTS, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return contracts.PVState{}, mapErr(err)
	}
	return s, nil
}

func (x *X) PVSetupVault(ctx context.Context, s contracts.PVSetup) error {
	uid := s.State.UserID
	return x.tx(ctx, func(t *sql.Tx) error {
		var n int
		if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_state WHERE user_id = ?`, uid).Scan(&n); err != nil {
			return mapErr(err)
		}
		if n > 0 {
			return fmt.Errorf("%w: vault already initialized", contracts.ErrConflict)
		}
		now := s.State.CreatedAt
		if _, err := x.exec(ctx, t,
			`INSERT INTO pv_state(user_id, lock_state, lock_reason, strict, sign_pub, inbox_pub, created_at, updated_at)
			 VALUES(?, 'ok', '', ?, ?, ?, @?, @?)`,
			uid, s.State.Strict, s.State.SignPub, s.State.InboxPub, now, now); err != nil {
			return err
		}
		if _, err := x.exec(ctx, t,
			`INSERT INTO pv_devices(user_id, id, name, pub_spki, created_at) VALUES(?,?,?,?,@?)`,
			uid, s.Device.ID, s.Device.Name, s.Device.PubSPKI, now); err != nil {
			return err
		}
		_, err := x.exec(ctx, t,
			`INSERT INTO pv_keywraps(user_id, id, kind, label, params, wrapped_uvk, created_at) VALUES(?,?,?,?,?,?,@?)`,
			uid, s.Keywrap.ID, s.Keywrap.Kind, s.Keywrap.Label, s.Keywrap.Params, s.Keywrap.WrappedUVK, now)
		return err
	})
}

func (x *X) PVSetStrict(ctx context.Context, userID string, strict bool, now int64) error {
	return notFoundIfZero(x.exec(ctx, x.db,
		`UPDATE pv_state SET strict = ?, updated_at = @? WHERE user_id = ?`, strict, now, userID))
}

func (x *X) PVLockVault(ctx context.Context, userID, reason string, now int64) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		n, err := x.exec(ctx, t,
			`UPDATE pv_state SET lock_state = 'reverify', lock_reason = ?, locked_at = @?, updated_at = @? WHERE user_id = ?`,
			reason, now, now, userID)
		if err := notFoundIfZero(n, err); err != nil {
			return err
		}
		_, err = x.exec(ctx, t, `DELETE FROM pv_session_open WHERE user_id = ?`, userID)
		return err
	})
}

func (x *X) PVResetVault(ctx context.Context, userID string) (int, error) {
	var n int
	err := x.tx(ctx, func(t *sql.Tx) error {
		if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_items WHERE user_id = ? AND UNSET(deleted_at)`, userID).Scan(&n); err != nil {
			return mapErr(err)
		}
		// pv_sites and pv_node_grants go with their items (ON DELETE CASCADE).
		for _, tbl := range []string{"pv_items", "pv_keywraps", "pv_devices", "pv_inbox", "pv_session_open", "pv_handshakes", "pv_recoveries", "pv_state"} {
			if _, err := x.exec(ctx, t, `DELETE FROM `+tbl+` WHERE user_id = ?`, userID); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

func (x *X) PVUnlockVault(ctx context.Context, userID string, now int64) error {
	return notFoundIfZero(x.exec(ctx, x.db,
		`UPDATE pv_state SET lock_state = 'ok', lock_reason = '', updated_at = @? WHERE user_id = ?`, now, userID))
}

// ---- keywraps ----

func (x *X) PVListKeywraps(ctx context.Context, userID string) ([]contracts.PVKeywrap, error) {
	rs, err := x.rows(ctx, x.db,
		`SELECT id, kind, label, params, wrapped_uvk, UNIX(created_at) FROM pv_keywraps WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVKeywrap{}
	for rs.Next() {
		var k contracts.PVKeywrap
		if err := rs.Scan(&k.ID, &k.Kind, &k.Label, &k.Params, &k.WrappedUVK, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rs.Err()
}

func (x *X) PVPutKeywrap(ctx context.Context, userID string, kw contracts.PVKeywrap) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		switch kw.Kind {
		case "recovery", "hub": // one of each; a new one replaces the old
			if _, err := x.exec(ctx, t, `DELETE FROM pv_keywraps WHERE user_id = ? AND kind = ?`, userID, kw.Kind); err != nil {
				return err
			}
		case "node":
			var n int
			if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_keywraps WHERE user_id = ? AND kind = 'node'`, userID).Scan(&n); err != nil {
				return mapErr(err)
			}
			if n >= contracts.PVMaxNodeWraps {
				return contracts.ErrPVLimit
			}
		}
		_, err := x.exec(ctx, t,
			`INSERT INTO pv_keywraps(user_id, id, kind, label, params, wrapped_uvk, created_at) VALUES(?,?,?,?,?,?,@?)`,
			userID, kw.ID, kw.Kind, kw.Label, kw.Params, kw.WrappedUVK, kw.CreatedAt)
		return err
	})
}

func (x *X) PVDeleteKeywrap(ctx context.Context, userID, id string) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		var kind string
		if err := x.row(ctx, t, `SELECT kind FROM pv_keywraps WHERE user_id = ? AND id = ?`, userID, id).Scan(&kind); err != nil {
			return mapErr(err)
		}
		if kind == "passphrase" || kind == "passkey" || kind == "recovery" {
			var others int
			if err := x.row(ctx, t,
				`SELECT COUNT(*) FROM pv_keywraps WHERE user_id = ? AND id <> ? AND kind IN ('passphrase','passkey','recovery')`,
				userID, id).Scan(&others); err != nil {
				return mapErr(err)
			}
			if others == 0 {
				return fmt.Errorf("%w: last keywrap", contracts.ErrConflict)
			}
		}
		_, err := x.exec(ctx, t, `DELETE FROM pv_keywraps WHERE user_id = ? AND id = ?`, userID, id)
		return err
	})
}

// ---- devices ----

func (x *X) PVAddDevice(ctx context.Context, userID string, d contracts.PVDevice) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		var n int
		if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_devices WHERE user_id = ? AND UNSET(revoked_at)`, userID).Scan(&n); err != nil {
			return mapErr(err)
		}
		if n >= contracts.PVMaxDevices {
			return contracts.ErrPVLimit
		}
		_, err := x.exec(ctx, t,
			`INSERT INTO pv_devices(user_id, id, name, pub_spki, created_at) VALUES(?,?,?,?,@?)`,
			userID, d.ID, d.Name, d.PubSPKI, d.CreatedAt)
		return err
	})
}

const deviceCols = `id, name, pub_spki, UNIX(created_at), UNIX(last_used_at), UNIX(revoked_at)`

func scanDevice(sc interface{ Scan(...any) error }) (contracts.PVDevice, error) {
	var d contracts.PVDevice
	err := sc.Scan(&d.ID, &d.Name, &d.PubSPKI, &d.CreatedAt, &d.LastUsedAt, &d.RevokedAt)
	return d, err
}

func (x *X) PVListDevices(ctx context.Context, userID string) ([]contracts.PVDevice, error) {
	rs, err := x.rows(ctx, x.db, `SELECT `+deviceCols+` FROM pv_devices WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVDevice{}
	for rs.Next() {
		d, err := scanDevice(rs)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rs.Err()
}

func (x *X) PVGetDevice(ctx context.Context, userID, id string) (contracts.PVDevice, error) {
	d, err := scanDevice(x.row(ctx, x.db, `SELECT `+deviceCols+` FROM pv_devices WHERE user_id = ? AND id = ?`, userID, id))
	return d, mapErr(err)
}

func (x *X) PVRevokeDevice(ctx context.Context, userID, id string, now int64) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		n, err := x.exec(ctx, t,
			`UPDATE pv_devices SET revoked_at = @? WHERE user_id = ? AND id = ? AND UNSET(revoked_at)`, now, userID, id)
		if err := notFoundIfZero(n, err); err != nil {
			return err
		}
		_, err = x.exec(ctx, t, `DELETE FROM pv_session_open WHERE user_id = ? AND device_id = ?`, userID, id)
		return err
	})
}

func (x *X) PVTouchDevice(ctx context.Context, userID, id string, now int64) error {
	_, err := x.exec(ctx, x.db, `UPDATE pv_devices SET last_used_at = @? WHERE user_id = ? AND id = ?`, now, userID, id)
	return err
}

// ---- items ----

const itemCols = `id, type, version, ct, wrapped_ik, size, blind_site, UNIX(deleted_at), UNIX(created_at), UNIX(updated_at)`

func scanItem(sc interface{ Scan(...any) error }) (contracts.PVItem, error) {
	var it contracts.PVItem
	err := sc.Scan(&it.ID, &it.Type, &it.Version, &it.CT, &it.WrappedIK, &it.Size, &it.BlindSite, &it.DeletedAt, &it.CreatedAt, &it.UpdatedAt)
	it.Deleted = it.DeletedAt != 0
	it.Sites = []string{}
	return it, err
}

func (x *X) sitesOf(ctx context.Context, r runner, userID, itemID string) ([]string, error) {
	rs, err := x.rows(ctx, r, `SELECT blind_site FROM pv_sites WHERE user_id = ? AND item_id = ? ORDER BY blind_site`, userID, itemID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []string{}
	for rs.Next() {
		var s string
		if err := rs.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rs.Err()
}

func (x *X) PVGetItem(ctx context.Context, userID, id string) (contracts.PVItem, error) {
	it, err := scanItem(x.row(ctx, x.db, `SELECT `+itemCols+` FROM pv_items WHERE user_id = ? AND id = ?`, userID, id))
	if err != nil {
		return contracts.PVItem{}, mapErr(err)
	}
	it.Sites, err = x.sitesOf(ctx, x.db, userID, id)
	return it, err
}

func (x *X) PVListItems(ctx context.Context, userID, typ string, since int64) ([]contracts.PVItem, error) {
	query := `SELECT ` + itemCols + ` FROM pv_items WHERE user_id = ?`
	args := []any{userID}
	if since > 0 {
		query += ` AND (UNSET(deleted_at) OR deleted_at > @?)`
		args = append(args, since)
	} else {
		query += ` AND UNSET(deleted_at)`
	}
	if typ != "" {
		query += ` AND type = ?`
		args = append(args, typ)
	}
	query += ` ORDER BY created_at, id`
	rs, err := x.rows(ctx, x.db, query, args...)
	if err != nil {
		return nil, err
	}
	var out []contracts.PVItem
	byID := map[string]int{}
	for rs.Next() {
		it, err := scanItem(rs)
		if err != nil {
			rs.Close()
			return nil, err
		}
		byID[it.ID] = len(out)
		out = append(out, it)
	}
	err = rs.Err()
	rs.Close()
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return []contracts.PVItem{}, nil
	}
	sr, err := x.rows(ctx, x.db, `SELECT item_id, blind_site FROM pv_sites WHERE user_id = ? ORDER BY blind_site`, userID)
	if err != nil {
		return nil, err
	}
	defer sr.Close()
	for sr.Next() {
		var iid, site string
		if err := sr.Scan(&iid, &site); err != nil {
			return nil, err
		}
		if i, ok := byID[iid]; ok {
			out[i].Sites = append(out[i].Sites, site)
		}
	}
	return out, sr.Err()
}

func (x *X) PVWriteItem(ctx context.Context, userID string, w contracts.PVItemWrite) (contracts.PVItemWriteResult, error) {
	var res contracts.PVItemWriteResult
	err := x.tx(ctx, func(t *sql.Tx) error {
		var (
			curVer   int64
			curType  string
			curIK    string
			deleted  int64
			existing = true
		)
		err := x.row(ctx, t, `SELECT version, type, wrapped_ik, UNIX(deleted_at) FROM pv_items WHERE user_id = ? AND id = ?`,
			userID, w.ID).Scan(&curVer, &curType, &curIK, &deleted)
		if errors.Is(err, sql.ErrNoRows) {
			existing = false
			curVer = 0
		} else if err != nil {
			return err
		}
		if !existing {
			if w.ExpectVersion != 0 {
				return &contracts.PVVersionConflict{Current: 0}
			}
			var n int
			if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_items WHERE user_id = ? AND UNSET(deleted_at)`, userID).Scan(&n); err != nil {
				return mapErr(err)
			}
			if n >= contracts.PVMaxItems {
				return contracts.ErrPVLimit
			}
			if _, err := x.exec(ctx, t,
				`INSERT INTO pv_items(user_id, id, type, version, ct, wrapped_ik, size, blind_site, created_at, updated_at)
				 VALUES(?,?,?,1,?,?,?,?,@?,@?)`,
				userID, w.ID, w.Type, nonNil(w.CT), w.WrappedIK, len(w.CT), w.BlindSite, w.Now, w.Now); err != nil {
				return err
			}
			res.IKChanged = true
		} else {
			if deleted != 0 || w.ExpectVersion != curVer {
				return &contracts.PVVersionConflict{Current: curVer}
			}
			if curType != w.Type {
				return fmt.Errorf("%w: item type is immutable", contracts.ErrConflict)
			}
			n, err := x.exec(ctx, t,
				`UPDATE pv_items SET version = version + 1, ct = ?, wrapped_ik = ?, size = ?, blind_site = ?, updated_at = @?
				 WHERE user_id = ? AND id = ? AND version = ?`,
				nonNil(w.CT), w.WrappedIK, len(w.CT), w.BlindSite, w.Now, userID, w.ID, w.ExpectVersion)
			if err != nil {
				return err
			}
			if n != 1 {
				return &contracts.PVVersionConflict{Current: curVer}
			}
			res.IKChanged = curIK != w.WrappedIK
		}
		if _, err := x.exec(ctx, t, `DELETE FROM pv_sites WHERE user_id = ? AND item_id = ?`, userID, w.ID); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, s := range w.Sites {
			if seen[s] {
				continue
			}
			seen[s] = true
			if _, err := x.exec(ctx, t, `INSERT INTO pv_sites(user_id, blind_site, item_id) VALUES(?,?,?)`, userID, s, w.ID); err != nil {
				return err
			}
		}
		// Grants: every holder must receive the new ciphertext. A rotated item
		// key leaves the stored sealed_ik stale, so those wait for a re-grant.
		gerr := "''"
		if res.IKChanged && existing {
			gerr = "'" + contracts.PVGrantRekeyPending + "'"
		}
		if _, err := x.exec(ctx, t,
			`UPDATE pv_node_grants SET state = 'queued', error = `+gerr+`, updated_at = @? WHERE user_id = ? AND item_id = ?`,
			w.Now, userID, w.ID); err != nil {
			return err
		}
		gr, err := x.rows(ctx, t, `SELECT node_id FROM pv_node_grants WHERE user_id = ? AND item_id = ? ORDER BY node_id`, userID, w.ID)
		if err != nil {
			return err
		}
		for gr.Next() {
			var nid string
			if err := gr.Scan(&nid); err != nil {
				gr.Close()
				return err
			}
			res.GrantNodes = append(res.GrantNodes, nid)
		}
		gr.Close()
		it, err := scanItem(x.row(ctx, t, `SELECT `+itemCols+` FROM pv_items WHERE user_id = ? AND id = ?`, userID, w.ID))
		if err != nil {
			return err
		}
		it.Sites = append([]string{}, w.Sites...)
		res.Item = it
		return nil
	})
	if err != nil {
		return contracts.PVItemWriteResult{}, err
	}
	return res, nil
}

func (x *X) PVDeleteItem(ctx context.Context, userID, id string, expectVersion, now int64) ([]string, int64, error) {
	var nodes []string
	var tomb int64
	err := x.tx(ctx, func(t *sql.Tx) error {
		var ver, deleted int64
		if err := x.row(ctx, t, `SELECT version, UNIX(deleted_at) FROM pv_items WHERE user_id = ? AND id = ?`, userID, id).Scan(&ver, &deleted); err != nil {
			return mapErr(err)
		}
		if deleted != 0 {
			tomb = ver
			return nil // already deleted: idempotent
		}
		if ver != expectVersion {
			return &contracts.PVVersionConflict{Current: ver}
		}
		gr, err := x.rows(ctx, t, `SELECT node_id FROM pv_node_grants WHERE user_id = ? AND item_id = ? ORDER BY node_id`, userID, id)
		if err != nil {
			return err
		}
		for gr.Next() {
			var nid string
			if err := gr.Scan(&nid); err != nil {
				gr.Close()
				return err
			}
			nodes = append(nodes, nid)
		}
		gr.Close()
		for _, q := range []string{
			`DELETE FROM pv_node_grants WHERE user_id = ? AND item_id = ?`,
			`DELETE FROM pv_sites WHERE user_id = ? AND item_id = ?`,
		} {
			if _, err := x.exec(ctx, t, q, userID, id); err != nil {
				return err
			}
		}
		tomb = ver + 1
		_, err = x.exec(ctx, t,
			`UPDATE pv_items SET version = ?, ct = ?, wrapped_ik = '', size = 0, blind_site = '', deleted_at = @?, updated_at = @?
			 WHERE user_id = ? AND id = ?`, tomb, []byte{}, now, now, userID, id)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	return nodes, tomb, nil
}

// ---- grants ----

const grantCols = `item_id, node_id, sealed_ik, state, applied_version, error, UNIX(updated_at)`

func (x *X) scanGrants(rs *sql.Rows) ([]contracts.PVGrant, error) {
	defer rs.Close()
	out := []contracts.PVGrant{}
	for rs.Next() {
		var g contracts.PVGrant
		if err := rs.Scan(&g.ItemID, &g.NodeID, &g.SealedIK, &g.State, &g.AppliedVersion, &g.Error, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rs.Err()
}

func (x *X) PVPutGrant(ctx context.Context, userID string, g contracts.PVGrant, sealedForVersion, now int64) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		var ver, deleted int64
		if err := x.row(ctx, t, `SELECT version, UNIX(deleted_at) FROM pv_items WHERE user_id = ? AND id = ?`, userID, g.ItemID).Scan(&ver, &deleted); err != nil {
			return mapErr(err)
		}
		if deleted != 0 {
			return contracts.ErrNotFound
		}
		if ver != sealedForVersion {
			return &contracts.PVVersionConflict{Current: ver}
		}
		_, err := x.exec(ctx, t,
			`INSERT INTO pv_node_grants(user_id, item_id, node_id, sealed_ik, state, applied_version, error, updated_at)
			 VALUES(?,?,?,?,'queued',0,'',@?)
			 ON CONFLICT(user_id, item_id, node_id) DO UPDATE SET
			   sealed_ik = excluded.sealed_ik, state = 'queued', applied_version = 0, error = '', updated_at = excluded.updated_at`,
			userID, g.ItemID, g.NodeID, g.SealedIK, now)
		return err
	})
}

func (x *X) PVListGrants(ctx context.Context, userID string) ([]contracts.PVGrant, error) {
	rs, err := x.rows(ctx, x.db, `SELECT `+grantCols+` FROM pv_node_grants WHERE user_id = ? ORDER BY item_id, node_id`, userID)
	if err != nil {
		return nil, err
	}
	return x.scanGrants(rs)
}

func (x *X) PVGrantsForItem(ctx context.Context, userID, itemID string) ([]contracts.PVGrant, error) {
	rs, err := x.rows(ctx, x.db, `SELECT `+grantCols+` FROM pv_node_grants WHERE user_id = ? AND item_id = ? ORDER BY node_id`, userID, itemID)
	if err != nil {
		return nil, err
	}
	return x.scanGrants(rs)
}

func (x *X) PVGrantsForNode(ctx context.Context, userID, nodeID string) ([]contracts.PVGrant, error) {
	rs, err := x.rows(ctx, x.db, `SELECT `+grantCols+` FROM pv_node_grants WHERE user_id = ? AND node_id = ? ORDER BY item_id`, userID, nodeID)
	if err != nil {
		return nil, err
	}
	return x.scanGrants(rs)
}

func (x *X) PVDeleteGrant(ctx context.Context, userID, itemID, nodeID string) error {
	return notFoundIfZero(x.exec(ctx, x.db,
		`DELETE FROM pv_node_grants WHERE user_id = ? AND item_id = ? AND node_id = ?`, userID, itemID, nodeID))
}

func (x *X) PVSetGrantState(ctx context.Context, userID, itemID, nodeID, state string, appliedVersion int64, errText string, now int64) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		if state == contracts.PVGrantApplied {
			// An ack for an older version must not mark a re-queued grant applied.
			var cur int64
			if err := x.row(ctx, t, `SELECT version FROM pv_items WHERE user_id = ? AND id = ?`, userID, itemID).Scan(&cur); err != nil {
				return mapErr(err)
			}
			if cur != appliedVersion {
				state = contracts.PVGrantQueued
			}
		}
		if len(errText) > 500 {
			errText = errText[:500]
		}
		return notFoundIfZero(x.exec(ctx, t,
			`UPDATE pv_node_grants SET state = ?, applied_version = ?, error = ?, updated_at = @?
			 WHERE user_id = ? AND item_id = ? AND node_id = ?`,
			state, appliedVersion, errText, now, userID, itemID, nodeID))
	})
}

// ---- node keys, roster ----

func (x *X) PVUpsertNodeKey(ctx context.Context, userID string, k contracts.PVNodeKey) error {
	_, err := x.exec(ctx, x.db,
		`INSERT INTO pv_node_keys(user_id, node_id, vault_pub, fp, updated_at) VALUES(?,?,?,?,@?)
		 ON CONFLICT(user_id, node_id) DO UPDATE SET vault_pub = excluded.vault_pub, fp = excluded.fp, updated_at = excluded.updated_at`,
		userID, k.NodeID, k.VaultPub, k.FP, k.UpdatedAt)
	return err
}

func (x *X) PVListNodeKeys(ctx context.Context, userID string) ([]contracts.PVNodeKey, error) {
	rs, err := x.rows(ctx, x.db, `SELECT node_id, vault_pub, fp, UNIX(updated_at) FROM pv_node_keys WHERE user_id = ? ORDER BY node_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVNodeKey{}
	for rs.Next() {
		var k contracts.PVNodeKey
		if err := rs.Scan(&k.NodeID, &k.VaultPub, &k.FP, &k.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rs.Err()
}

func (x *X) PVSetRoster(ctx context.Context, userID, roster, sig string, ts, now int64) error {
	n, err := x.exec(ctx, x.db,
		`UPDATE pv_state SET roster = ?, roster_sig = ?, roster_ts = ?, updated_at = @? WHERE user_id = ? AND roster_ts < ?`,
		roster, sig, ts, now, userID, ts)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := x.PVGetState(ctx, userID); err != nil {
			return err
		}
		return fmt.Errorf("%w: roster ts is not newer", contracts.ErrConflict)
	}
	return nil
}

// ---- inbox ----

func (x *X) PVInboxPut(ctx context.Context, userID string, it contracts.PVInboxItem) error {
	if len(it.Sealed) > contracts.PVMaxInboxBytes {
		return contracts.ErrPVLimit
	}
	return x.tx(ctx, func(t *sql.Tx) error {
		var have int
		if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_inbox WHERE user_id = ? AND id = ?`, userID, it.ID).Scan(&have); err != nil {
			return mapErr(err)
		}
		if have > 0 {
			return nil // idempotent upsert by node-chosen id
		}
		var n int
		if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_inbox WHERE user_id = ?`, userID).Scan(&n); err != nil {
			return mapErr(err)
		}
		if n >= contracts.PVMaxInbox {
			return contracts.ErrPVLimit
		}
		_, err := x.exec(ctx, t, `INSERT INTO pv_inbox(user_id, id, node_id, sealed, created_at) VALUES(?,?,?,?,@?)`,
			userID, it.ID, it.NodeID, it.Sealed, it.CreatedAt)
		return err
	})
}

func (x *X) PVInboxList(ctx context.Context, userID string) ([]contracts.PVInboxItem, error) {
	rs, err := x.rows(ctx, x.db, `SELECT id, node_id, sealed, UNIX(created_at) FROM pv_inbox WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVInboxItem{}
	for rs.Next() {
		var it contracts.PVInboxItem
		if err := rs.Scan(&it.ID, &it.NodeID, &it.Sealed, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rs.Err()
}

func (x *X) PVInboxDelete(ctx context.Context, userID, id string) error {
	return notFoundIfZero(x.exec(ctx, x.db, `DELETE FROM pv_inbox WHERE user_id = ? AND id = ?`, userID, id))
}

// ---- peer deliveries ----

func (x *X) PVPeerPut(ctx context.Context, userID string, it contracts.PVPeerItem) error {
	if len(it.Sealed) > contracts.PVMaxPeerSealed {
		return contracts.ErrPVLimit
	}
	return x.tx(ctx, func(t *sql.Tx) error {
		if _, err := x.exec(ctx, t, `DELETE FROM pv_peer WHERE user_id = ? AND to_node = ? AND created_at < @?`,
			userID, it.ToNode, it.CreatedAt-contracts.PVPeerKeep); err != nil {
			return err
		}
		var have int
		if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_peer WHERE user_id = ? AND to_node = ? AND id = ?`, userID, it.ToNode, it.ID).Scan(&have); err != nil {
			return mapErr(err)
		}
		if have > 0 {
			return nil
		}
		var n int
		if err := x.row(ctx, t, `SELECT COUNT(*) FROM pv_peer WHERE user_id = ? AND to_node = ?`, userID, it.ToNode).Scan(&n); err != nil {
			return mapErr(err)
		}
		if n >= contracts.PVMaxPeer {
			return contracts.ErrPVLimit
		}
		_, err := x.exec(ctx, t, `INSERT INTO pv_peer(user_id, to_node, id, from_node, sealed, created_at) VALUES(?,?,?,?,?,@?)`,
			userID, it.ToNode, it.ID, it.FromNode, it.Sealed, it.CreatedAt)
		return err
	})
}

func (x *X) PVPeerList(ctx context.Context, userID, toNode string, limit int) ([]contracts.PVPeerItem, error) {
	if limit <= 0 || limit > contracts.PVMaxPeer {
		limit = contracts.PVMaxPeer
	}
	rs, err := x.rows(ctx, x.db, `SELECT id, from_node, sealed, UNIX(created_at) FROM pv_peer WHERE user_id = ? AND to_node = ? ORDER BY created_at, id LIMIT ?`,
		userID, toNode, limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVPeerItem{}
	for rs.Next() {
		it := contracts.PVPeerItem{ToNode: toNode}
		if err := rs.Scan(&it.ID, &it.FromNode, &it.Sealed, &it.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rs.Err()
}

func (x *X) PVPeerDelete(ctx context.Context, userID, toNode, id string) error {
	return notFoundIfZero(x.exec(ctx, x.db, `DELETE FROM pv_peer WHERE user_id = ? AND to_node = ? AND id = ?`, userID, toNode, id))
}

// ---- open flags ----

func (x *X) PVSetOpen(ctx context.Context, o contracts.PVOpen) error {
	_, err := x.exec(ctx, x.db,
		`INSERT INTO pv_session_open(session_id, user_id, scope, open_until, device_id) VALUES(?,?,?,?,?)
		 ON CONFLICT(session_id) DO UPDATE SET user_id = excluded.user_id, scope = excluded.scope,
		   open_until = excluded.open_until, device_id = excluded.device_id`,
		o.SessionID, o.UserID, o.Scope, o.OpenUntil, o.DeviceID)
	return err
}

func (x *X) PVGetOpen(ctx context.Context, sessionID string) (contracts.PVOpen, error) {
	var o contracts.PVOpen
	o.SessionID = sessionID
	err := x.row(ctx, x.db, `SELECT user_id, scope, open_until, device_id FROM pv_session_open WHERE session_id = ?`, sessionID).
		Scan(&o.UserID, &o.Scope, &o.OpenUntil, &o.DeviceID)
	return o, mapErr(err)
}

func (x *X) PVDeleteOpen(ctx context.Context, sessionID string) error {
	_, err := x.exec(ctx, x.db, `DELETE FROM pv_session_open WHERE session_id = ?`, sessionID)
	return err
}

// ---- handshakes ----

func (x *X) PVCreateHandshake(ctx context.Context, h contracts.PVHandshake) error {
	_, err := x.exec(ctx, x.db,
		`INSERT INTO pv_handshakes(id, user_id, session_id, device_id, challenge, origin, created_at, expires_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		h.ID, h.UserID, h.SessionID, h.DeviceID, h.Challenge, h.Origin, h.CreatedAt, h.ExpiresAt)
	return err
}

func (x *X) PVGetHandshake(ctx context.Context, userID, id string) (contracts.PVHandshake, error) {
	var h contracts.PVHandshake
	var used sql.NullInt64
	err := x.row(ctx, x.db,
		`SELECT id, user_id, session_id, device_id, challenge, origin, created_at, expires_at, used_at, sig_hash
		 FROM pv_handshakes WHERE id = ? AND user_id = ?`, id, userID).
		Scan(&h.ID, &h.UserID, &h.SessionID, &h.DeviceID, &h.Challenge, &h.Origin, &h.CreatedAt, &h.ExpiresAt, &used, &h.SigHash)
	if err != nil {
		return contracts.PVHandshake{}, mapErr(err)
	}
	h.Used = used.Valid
	h.UsedAt = used.Int64
	return h, nil
}

func (x *X) PVUseHandshake(ctx context.Context, userID, id string, usedAt int64, sigHash string) error {
	n, err := x.exec(ctx, x.db,
		`UPDATE pv_handshakes SET used_at = ?, sig_hash = ? WHERE id = ? AND user_id = ? AND used_at IS NULL`,
		usedAt, sigHash, id, userID)
	if err != nil {
		return err
	}
	if n != 1 {
		return contracts.ErrPVHandshakeUsed
	}
	return nil
}

// ---- recoveries ----

const recCols = `id, node_id, status, sealed_request, sealed_uvk, attempts_left, ready_at, cancel_hash, UNIX(created_at), UNIX(resolved_at)`

func scanRecovery(sc interface{ Scan(...any) error }) (contracts.PVRecovery, error) {
	var r contracts.PVRecovery
	err := sc.Scan(&r.ID, &r.NodeID, &r.Status, &r.SealedRequest, &r.SealedUVK, &r.AttemptsLeft, &r.ReadyAt, &r.CancelHash, &r.CreatedAt, &r.ResolvedAt)
	return r, err
}

func (x *X) PVCreateRecovery(ctx context.Context, userID string, r contracts.PVRecovery) error {
	_, err := x.exec(ctx, x.db,
		`INSERT INTO pv_recoveries(user_id, id, node_id, status, sealed_request, attempts_left, ready_at, cancel_hash, created_at)
		 VALUES(?,?,?,?,?,?,?,?,@?)`,
		userID, r.ID, r.NodeID, r.Status, r.SealedRequest, r.AttemptsLeft, r.ReadyAt, r.CancelHash, r.CreatedAt)
	return err
}

func (x *X) PVLatestRecovery(ctx context.Context, userID string) (contracts.PVRecovery, error) {
	r, err := scanRecovery(x.row(ctx, x.db,
		`SELECT `+recCols+` FROM pv_recoveries WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, userID))
	return r, mapErr(err)
}

func (x *X) PVGetRecovery(ctx context.Context, userID, id string) (contracts.PVRecovery, error) {
	r, err := scanRecovery(x.row(ctx, x.db, `SELECT `+recCols+` FROM pv_recoveries WHERE user_id = ? AND id = ?`, userID, id))
	return r, mapErr(err)
}

func (x *X) PVUpdateRecovery(ctx context.Context, userID, id, status, sealedUVK string, attemptsLeft int, readyAt, now int64) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		r, err := scanRecovery(x.row(ctx, t, `SELECT `+recCols+` FROM pv_recoveries WHERE user_id = ? AND id = ?`, userID, id))
		if err != nil {
			return mapErr(err)
		}
		if sealedUVK == "" {
			sealedUVK = r.SealedUVK
		}
		if readyAt <= 0 {
			readyAt = r.ReadyAt
		}
		if attemptsLeft < 0 {
			attemptsLeft = r.AttemptsLeft
		}
		if status == contracts.PVRecFailed || status == contracts.PVRecCancelled {
			_, err = x.exec(ctx, t,
				`UPDATE pv_recoveries SET status = ?, sealed_uvk = ?, attempts_left = ?, ready_at = ?, resolved_at = @? WHERE user_id = ? AND id = ?`,
				status, sealedUVK, attemptsLeft, readyAt, now, userID, id)
			return err
		}
		_, err = x.exec(ctx, t,
			`UPDATE pv_recoveries SET status = ?, sealed_uvk = ?, attempts_left = ?, ready_at = ? WHERE user_id = ? AND id = ?`,
			status, sealedUVK, attemptsLeft, readyAt, userID, id)
		return err
	})
}

// ---- maintenance ----

func (x *X) PVCleanup(ctx context.Context, now int64) error {
	for _, q := range []struct {
		sql string
		arg int64
	}{
		{`DELETE FROM pv_handshakes WHERE created_at < ?`, now - contracts.PVHandshakeKeep},
		{`DELETE FROM pv_items WHERE ISSET(deleted_at) AND deleted_at < @?`, now - contracts.PVTombstoneKeep},
		{`DELETE FROM pv_session_open WHERE open_until < ?`, now},
	} {
		if _, err := x.exec(ctx, x.db, q.sql, q.arg); err != nil {
			return err
		}
	}
	return nil
}
