package pg

import (
	"context"
	"fmt"

	"github.com/synus/hub/internal/contracts"
)

var _ contracts.GatewayBotStore = (*Store)(nil)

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
	q := `SELECT user_id, node_id, platform, bot_id, updated_at FROM gateway_bots WHERE user_id=$1`
	args := []any{userID}
	if nodeID != "" {
		q += ` AND node_id=$2`
		args = append(args, nodeID)
	}
	rows, err := s.pool.Query(ctx, q+` ORDER BY node_id, platform`, args...)
	if err != nil {
		return nil, mapErr("list gateway bots", err)
	}
	defer rows.Close()
	out := []contracts.GatewayBot{}
	for rows.Next() {
		var g contracts.GatewayBot
		if err := rows.Scan(&g.UserID, &g.NodeID, &g.Platform, &g.BotID, &g.UpdatedAt); err != nil {
			return nil, mapErr("scan gateway bot", err)
		}
		g.UpdatedAt = g.UpdatedAt.UTC()
		out = append(out, g)
	}
	return out, mapErr("list gateway bots", rows.Err())
}

// SetGatewayBot implements contracts.GatewayBotStore.
func (s *Store) SetGatewayBot(ctx context.Context, userID, nodeID, platform, botID string) error {
	if err := checkGatewayKey(userID, nodeID, platform); err != nil {
		return err
	}
	if botID == "" {
		return fmt.Errorf("store: gateway bot needs a bot: %w", contracts.ErrInvalidTransition)
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO gateway_bots(user_id, node_id, platform, bot_id, updated_at) VALUES($1,$2,$3,$4,$5)
		 ON CONFLICT (user_id, node_id, platform) DO UPDATE SET bot_id=EXCLUDED.bot_id, updated_at=EXCLUDED.updated_at`,
		userID, nodeID, platform, botID, nowSec())
	return mapErr("set gateway bot", err)
}

// DeleteGatewayBot implements contracts.GatewayBotStore.
func (s *Store) DeleteGatewayBot(ctx context.Context, userID, nodeID, platform string) error {
	if err := checkGatewayKey(userID, nodeID, platform); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM gateway_bots WHERE user_id=$1 AND node_id=$2 AND platform=$3`, userID, nodeID, platform)
	return mapErr("delete gateway bot", err)
}
