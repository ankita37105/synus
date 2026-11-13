package connectors

import (
	"context"
	"errors"
	"time"
)

var _ Custodian = (*Manager)(nil)

// ---- hub mode: no key, no refresh token ----

// normUse is the Use of ctx with the defaults the custodian request would get.
func normUse(ctx context.Context) Use {
	u := UseFrom(ctx)
	if u.Tool == "" {
		u.Tool = "api"
	}
	if u.Purpose == "" {
		u.Purpose = "mcp_call"
	}
	return u
}

func (m *Manager) custodyToken(ctx context.Context, userID, id string) (CustodyToken, error) {
	u := normUse(ctx)
	return m.kd.Token(ctx, userID, CustodyTokenReq{
		ConnectorID: id, NodeID: u.NodeID, Tool: u.Tool, Purpose: u.Purpose, TaskID: u.TaskID,
	})
}

// hubToken gets a short-lived access token from keyd (cached in memory per
// user and connector). The refresh token never reaches this process.
func (m *Manager) hubToken(ctx context.Context, userID, id string) (Token, error) {
	key := tokenKey(id, normUse(ctx), "")
	if t, ok := m.tcache.get(userID, key, m.now()); ok {
		return t, nil
	}
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return Token{}, err
	}
	if rec.Type == TypeMCP && rec.MCPAuth != AuthOAuth {
		return Token{}, ErrWrongType
	}
	g, err := m.custodyToken(ctx, userID, id)
	if err != nil {
		return Token{}, err
	}
	t := Token{AccessToken: g.Secret, Expiry: g.Expiry, Scopes: append([]string(nil), rec.Scopes...), Account: rec.Account}
	m.tcache.put(userID, key, t, m.now())
	return t, nil
}

func (m *Manager) hubMCPSecret(ctx context.Context, userID, id string) (string, error) {
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return "", err
	}
	if rec.Type != TypeMCP {
		return "", ErrWrongType
	}
	switch rec.MCPAuth {
	case AuthOAuth:
		t, err := m.hubToken(ctx, userID, id)
		return t.AccessToken, err
	case AuthNone:
		return "", nil
	}
	key := tokenKey(id, normUse(ctx), "#secret")
	if t, ok := m.tcache.get(userID, key, m.now()); ok {
		return t.AccessToken, nil
	}
	g, err := m.custodyToken(ctx, userID, id)
	if err != nil {
		return "", err
	}
	m.tcache.put(userID, key, Token{AccessToken: g.Secret}, m.now())
	return g.Secret, nil
}

// ForgetTokens drops cached access tokens of a connector (reconnect, delete,
// lock). Safe in every mode.
func (m *Manager) ForgetTokens(userID, id string) { m.tcache.drop(userID, id) }

// ---- custodian mode (inside keyd) ----

// MintToken implements Custodian.
func (m *Manager) MintToken(ctx context.Context, userID, id string) (string, time.Time, error) {
	rec, sb, err := m.load(ctx, userID, id)
	if err != nil {
		return "", time.Time{}, err
	}
	if rec.Type == TypeMCP {
		switch rec.MCPAuth {
		case AuthNone:
			return "", time.Time{}, nil
		case AuthOAuth:
		default:
			return sb.MCPSecret, time.Time{}, nil
		}
	}
	t, err := m.AccessToken(ctx, userID, id)
	if err != nil {
		return "", time.Time{}, err
	}
	return t.AccessToken, t.Expiry, nil
}

// RevokeAtProvider implements Custodian.
func (m *Manager) RevokeAtProvider(ctx context.Context, userID, id string) error {
	rec, sb, err := m.load(ctx, userID, id)
	if err != nil {
		return err
	}
	m.revoke(ctx, rec, sb)
	return nil
}

// Touch implements Custodian: load upgrades an old-format blob as a side effect.
func (m *Manager) Touch(ctx context.Context, userID, id string) error {
	_, _, err := m.load(ctx, userID, id)
	return err
}

// ReplaceBlob implements Custodian.
func (m *Manager) ReplaceBlob(ctx context.Context, userID, id string, f func(rec Record) ([]byte, error)) error {
	if _, err := m.st.GetConnector(ctx, userID, id); err != nil {
		return err
	}
	unlock, err := m.lockConnector(ctx, userID, id)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return err
	}
	nb, err := f(rec)
	if err != nil {
		return err
	}
	if len(nb) == 0 {
		return errors.New("connectors: empty blob")
	}
	next := rec
	next.Blob = nb
	next.UpdatedAt = m.now().UTC()
	return m.st.UpdateConnector(ctx, next, rec.Blob)
}
