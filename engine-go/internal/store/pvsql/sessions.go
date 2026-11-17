package pvsql

// sessions.go: contracts.PVSessionStore over database/sql for SQLite and Postgres. All columns are
// plain integers (unix seconds) on both engines, so no dialect rewriting is needed beyond `?`.

import (
	"context"
	"database/sql"
	"errors"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.PVSessionStore = (*X)(nil)

func (x *X) PVReplaceSessionHealth(ctx context.Context, userID, nodeID string, rows []contracts.PVSessionHealth, now int64) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		if _, err := x.exec(ctx, t, `DELETE FROM pv_session_health WHERE user_id = ? AND node_id = ?`, userID, nodeID); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := x.exec(ctx, t,
				`INSERT INTO pv_session_health(user_id, node_id, blind_site, status, captured_at, updated_at) VALUES(?,?,?,?,?,?)
				 ON CONFLICT(user_id, node_id, blind_site) DO UPDATE SET status = excluded.status, captured_at = excluded.captured_at, updated_at = excluded.updated_at`,
				userID, nodeID, r.BlindSite, r.Status, r.CapturedAt, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (x *X) PVListSessionHealth(ctx context.Context, userID string) ([]contracts.PVSessionHealth, error) {
	rs, err := x.rows(ctx, x.db, `SELECT node_id, blind_site, status, captured_at, updated_at FROM pv_session_health
		WHERE user_id = ? ORDER BY blind_site, node_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVSessionHealth{}
	for rs.Next() {
		var h contracts.PVSessionHealth
		if err := rs.Scan(&h.NodeID, &h.BlindSite, &h.Status, &h.CapturedAt, &h.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rs.Err()
}

func (x *X) PVDeleteSessionHealth(ctx context.Context, userID, blindSite string) error {
	return x.tx(ctx, func(t *sql.Tx) error {
		if _, err := x.exec(ctx, t, `DELETE FROM pv_session_health WHERE user_id = ? AND blind_site = ?`, userID, blindSite); err != nil {
			return err
		}
		_, err := x.exec(ctx, t, `DELETE FROM pv_refresh WHERE user_id = ? AND blind_site = ?`, userID, blindSite)
		return err
	})
}

func (x *X) PVListSites(ctx context.Context, userID string) ([]contracts.PVSite, error) {
	rs, err := x.rows(ctx, x.db, `SELECT blind_site, single_session, owner_node, updated_at FROM pv_site_policy
		WHERE user_id = ? ORDER BY blind_site`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVSite{}
	for rs.Next() {
		var s contracts.PVSite
		var ss int
		if err := rs.Scan(&s.BlindSite, &ss, &s.OwnerNode, &s.UpdatedAt); err != nil {
			return nil, err
		}
		s.SingleSession = ss != 0
		out = append(out, s)
	}
	return out, rs.Err()
}

func (x *X) PVPutSite(ctx context.Context, userID string, s contracts.PVSite, now int64) error {
	if !s.SingleSession {
		_, err := x.exec(ctx, x.db, `DELETE FROM pv_site_policy WHERE user_id = ? AND blind_site = ?`, userID, s.BlindSite)
		return err
	}
	_, err := x.exec(ctx, x.db,
		`INSERT INTO pv_site_policy(user_id, blind_site, single_session, owner_node, updated_at) VALUES(?,?,1,?,?)
		 ON CONFLICT(user_id, blind_site) DO UPDATE SET single_session = 1, owner_node = excluded.owner_node, updated_at = excluded.updated_at`,
		userID, s.BlindSite, s.OwnerNode, now)
	return err
}

func (x *X) PVBeginRefresh(ctx context.Context, userID, blindSite, nodeID string, now, minGap int64) (bool, int64, error) {
	var ok bool
	var retry int64
	err := x.tx(ctx, func(t *sql.Tx) error {
		var started int64
		err := x.row(ctx, t, `SELECT started_at FROM pv_refresh WHERE user_id = ? AND blind_site = ?`, userID, blindSite).Scan(&started)
		switch {
		case err == nil:
			if now-started < minGap {
				retry = minGap - (now - started)
				return nil
			}
		case errors.Is(err, sql.ErrNoRows):
		default:
			return err
		}
		ok = true
		_, err = x.exec(ctx, t,
			`INSERT INTO pv_refresh(user_id, blind_site, node_id, task_id, state, error, started_at, updated_at) VALUES(?,?,?,'',?,'',?,?)
			 ON CONFLICT(user_id, blind_site) DO UPDATE SET node_id = excluded.node_id, task_id = '', state = excluded.state,
			   error = '', started_at = excluded.started_at, updated_at = excluded.updated_at`,
			userID, blindSite, nodeID, contracts.PVRefreshRunning, now, now)
		return err
	})
	return ok, retry, err
}

func (x *X) PVFinishRefresh(ctx context.Context, userID, blindSite, taskID, state, errText string, now int64) error {
	_, err := x.exec(ctx, x.db,
		`UPDATE pv_refresh SET state = ?, error = ?, task_id = CASE WHEN CAST(? AS text) <> '' THEN CAST(? AS text) ELSE task_id END, updated_at = ?
		 WHERE user_id = ? AND blind_site = ?`, state, errText, taskID, taskID, now, userID, blindSite)
	return err
}

func (x *X) PVListRefresh(ctx context.Context, userID string) ([]contracts.PVRefresh, error) {
	rs, err := x.rows(ctx, x.db, `SELECT blind_site, node_id, task_id, state, error, started_at, updated_at FROM pv_refresh
		WHERE user_id = ? ORDER BY blind_site`, userID)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []contracts.PVRefresh{}
	for rs.Next() {
		var r contracts.PVRefresh
		if err := rs.Scan(&r.BlindSite, &r.NodeID, &r.TaskID, &r.State, &r.Error, &r.StartedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}
