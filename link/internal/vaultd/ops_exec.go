package vaultd

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

var (
	nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]+`)
	hex64Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// EnvPrefix returns SYNUS_SECRET_<LABEL> for a label (LABEL upper-snake).
func EnvPrefix(label string) string {
	return "SYNUS_SECRET_" + strings.ToUpper(strings.Trim(nonAlnum.ReplaceAllString(label, "_"), "_"))
}

func opApprovalIssue(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Labels     []string `json:"labels"`
		ArgvSHA256 string   `json:"argv_sha256"`
		TTL        int      `json:"ttl_s"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if len(a.Labels) == 0 || len(a.Labels) > 16 || !hex64Re.MatchString(strings.ToLower(a.ArgvSHA256)) {
		return nil, errf("bad_request", "labels and argv_sha256 are required")
	}
	ttl := a.TTL
	if ttl <= 0 {
		ttl = 300
	}
	if ttl > 600 {
		ttl = 600
	}
	tok := enc(randBytes(32))
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	for k, v := range d.approvals { // drop expired tokens
		if now.After(v.expires) {
			delete(d.approvals, k)
		}
	}
	if len(d.approvals) >= 256 {
		return nil, errf("rate_limited", "too many open approvals")
	}
	d.approvals[tokenKey(tok)] = &approval{labels: canonLabels(a.Labels), argv: strings.ToLower(a.ArgvSHA256),
		expires: now.Add(time.Duration(ttl) * time.Second)}
	return map[string]any{"approval_token": tok}, nil
}

// consumeApproval validates and burns a token. Any lookup of a known token consumes it.
func (d *Daemon) consumeApproval(tok string, labels []string, argv string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	k := tokenKey(tok)
	ap := d.approvals[k]
	if ap == nil {
		return errf("approval_invalid", "approval token is unknown or already used")
	}
	delete(d.approvals, k)
	if d.now().After(ap.expires) {
		return errf("approval_invalid", "approval token expired")
	}
	if subtle.ConstantTimeCompare([]byte(ap.labels), []byte(canonLabels(labels))) != 1 ||
		subtle.ConstantTimeCompare([]byte(ap.argv), []byte(strings.ToLower(argv))) != 1 {
		return errf("approval_invalid", "approval does not cover this command")
	}
	return nil
}

func opExecEnv(_ context.Context, d *Daemon, p Peer, args json.RawMessage, aud *auditInfo) (any, error) {
	var a struct {
		Labels     []string `json:"labels"`
		Token      string   `json:"approval_token"`
		ArgvSHA256 string   `json:"argv_sha256"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if p.UID != d.Cfg.AgentUID {
		return nil, errf("unauthorized_peer", "exec_env is only for the synus-secrets CLI")
	}
	// Caller attestation (PVAULT-NODE 3.3): SO_PEERCRED uid above plus the single-use approval token below.
	// There is deliberately no /proc/<pid>/exe check: reading another user's exe link needs CAP_SYS_PTRACE.
	if len(a.Labels) == 0 || len(a.Labels) > 16 || !hex64Re.MatchString(strings.ToLower(a.ArgvSHA256)) {
		return nil, errf("bad_request", "labels and argv_sha256 are required")
	}
	aud.label = strings.Join(a.Labels, ",")
	if a.Token == "" {
		return nil, errf("approval_required", "the user must approve this command first")
	}
	if err := d.consumeApproval(a.Token, a.Labels, a.ArgvSHA256); err != nil {
		return nil, err
	}
	env := map[string]string{}
	refs := map[string]string{}
	for _, l := range a.Labels {
		it, err := d.pickItem(l, "login", "env")
		if err != nil {
			return nil, err
		}
		lab := it.label()
		switch it.Type {
		case "env":
			name := ps(it.P, "name")
			if name == "" {
				name = strings.TrimPrefix(EnvPrefix(lab), "SYNUS_SECRET_")
			}
			env[name] = ps(it.P, "value")
			refs[name] = lab + ".value"
		case "login":
			pre := EnvPrefix(lab)
			env[pre+"_USERNAME"], refs[pre+"_USERNAME"] = ps(it.P, "username"), lab+".username"
			env[pre+"_PASSWORD"], refs[pre+"_PASSWORD"] = ps(it.P, "password"), lab+".password"
			env[pre+"_SITE_URL"] = ps(it.P, "url")
			if n := ps(it.P, "notes"); n != "" {
				env[pre+"_EXTRA"], refs[pre+"_EXTRA"] = n, lab+".notes"
			}
			if v, ok := it.field("totp"); ok {
				env[pre+"_TOTP"], refs[pre+"_TOTP"] = v, lab+".totp"
			}
		}
	}
	return map[string]any{"env": env, "refs": refs}, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ArgvSHA256 is the hex SHA-256 of argv joined with NUL: the value an exec approval is bound to.
func ArgvSHA256(argv []string) string {
	sum := sha256.Sum256([]byte(strings.Join(argv, "\x00")))
	return hex.EncodeToString(sum[:])
}
