package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.GatewayBotStore = (*Store)(nil)

// gateway_bots lives in control.db and is created lazily (RESERVED.md rule).
const schemaGatewayBots = `
CREATE TABLE IF NOT EXISTS gateway_bots(
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id    TEXT NOT NULL,
  platform   TEXT NOT NULL,
  bot_id     TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, node_id, platform)
);
`

var (
	gatewayBotsSchemaDone sync.Map // *Store -> struct{}
	gatewayBotsSchemaMu   sync.Mutex
)

func (s *Store) gatewayBotsDB(ctx context.Context) (*sql.DB, error) {
	if _, ok := gatewayBotsSchemaDone.Load(s); ok {
		return s.control, nil
	}
	gatewayBotsSchemaMu.Lock()
	defer gatewayBotsSchemaMu.Unlock()
	if _, ok := gatewayBotsSchemaDone.Load(s); ok {
		return s.control, nil
	}
	if _, err := s.control.ExecContext(ctx, schemaGatewayBots); err != nil {
		return nil, fmt.Errorf("store: apply gateway bots schema: %w", err)
	}
	gatewayBotsSchemaDone.Store(s, struct{}{})
	return s.control, nil
}

func checkGatewayKey(userID, nodeID, platform string) error {
	if err := validateUserID(userID); err != nil {
		return err
	}
	if nodeID == "" || !contracts.ValidGatewayPlatform(platform) {
		return fmt.Errorf("store: gateway bot needs a server and a known platform: %w", contracts.ErrInvalidTransition)
	}
	return nil
}

// ListGatewayBots implements contracts.GatewayBotStore.
func (s *Store) ListGatewayBots(ctx context.Context, userID, nodeID string) ([]contracts.GatewayBot, error) {
	if err := validateUserID(userID); err != nil {
		return nil, err
	}
	db, err := s.gatewayBotsDB(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT user_id, node_id, platform, bot_id, updated_at FROM gateway_bots WHERE user_id=?`
	args := []any{userID}
	if nodeID != "" {
		q += ` AND node_id=?`
		args = append(args, nodeID)
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY node_id, platform`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.GatewayBot{}
	for rows.Next() {
		var g contracts.GatewayBot
		var at int64
		if err := rows.Scan(&g.UserID, &g.NodeID, &g.Platform, &g.BotID, &at); err != nil {
			return nil, err
		}
		g.UpdatedAt = time.Unix(at, 0).UTC()
		out = append(out, g)
	}
	return out, rows.Err()
}

// SetGatewayBot implements contracts.GatewayBotStore.
func (s *Store) SetGatewayBot(ctx context.Context, userID, nodeID, platform, botID string) error {
	if err := checkGatewayKey(userID, nodeID, platform); err != nil {
		return err
	}
	if botID == "" {
		return fmt.Errorf("store: gateway bot needs a bot: %w", contracts.ErrInvalidTransition)
	}
	db, err := s.gatewayBotsDB(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx,
		`INSERT INTO gateway_bots(user_id, node_id, platform, bot_id, updated_at) VALUES(?,?,?,?,?)
		 ON CONFLICT(user_id, node_id, platform) DO UPDATE SET bot_id=excluded.bot_id, updated_at=excluded.updated_at`,
		userID, nodeID, platform, botID, time.Now().UTC().Unix())
	return err
}

// DeleteGatewayBot implements contracts.GatewayBotStore.
func (s *Store) DeleteGatewayBot(ctx context.Context, userID, nodeID, platform string) error {
	if err := checkGatewayKey(userID, nodeID, platform); err != nil {
		return err
	}
	db, err := s.gatewayBotsDB(ctx)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM gateway_bots WHERE user_id=? AND node_id=? AND platform=?`, userID, nodeID, platform)
	return err
}
