package pg

import (
	"context"
	"encoding/json"
)

// AuditEntry is one security-relevant event (login, node added, secret pushed...).
type AuditEntry struct {
	UserID string // "" = no user (e.g. failed login for unknown email)
	Actor  string // "user", "node:<id>", "system"
	Action string // e.g. "secret.create"
	Target string // affected resource id
	IP     string
	Meta   json.RawMessage // non-secret JSON object; nil = {}
}

// LogAudit appends to audit_log. It is not part of contracts.Store; the hub can
// type-assert for `interface{ LogAudit(...) }` or hold the *pg.Store directly.
func (s *Store) LogAudit(ctx context.Context, e AuditEntry) error {
	var uid any
	if e.UserID != "" {
		uid = e.UserID
	}
	meta := "{}"
	if len(e.Meta) > 0 {
		meta = string(e.Meta)
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO audit_log(user_id, actor, action, target, meta, ip) VALUES($1,$2,$3,$4,$5::text::jsonb,$6)`,
		uid, e.Actor, e.Action, e.Target, meta, e.IP)
	return mapErr("audit log", err)
}
