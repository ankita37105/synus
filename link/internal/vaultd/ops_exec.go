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

// opApprovalIssue (link uid only) mints the single-use token for ONE exact command: the labels, the sha256 of
// argv, and the ExecBind digest (resolved executable path + its content hash, cwd, hashes of file arguments),
// all computed here from the command itself.
func opApprovalIssue(_ context.Context, d *Daemon, _ Peer, args json.RawMessage, _ *auditInfo) (any, error) {
	var a struct {
		Labels     []string `json:"labels"`
		Argv       []string `json:"argv"`
		Cwd        string   `json:"cwd"`
		ArgvSHA256 string   `json:"argv_sha256"`
		TTL        int      `json:"ttl_s"`
		// Expect is what the link showed the user. vaultd refuses to issue when the executable or a file
		// argument it can read no longer matches (the agent swapped it after the card was answered).
		Expect *ExecBind `json:"expect,omitempty"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, err
	}
	if len(a.Labels) == 0 || len(a.Labels) > 16 {
		return nil, errf("bad_request", "labels, argv and cwd are required")
	}
	if err := checkArgv(a.Argv); err != nil {
		return nil, err
	}
	argv := ArgvSHA256(a.Argv)
	if a.ArgvSHA256 != "" && !strings.EqualFold(a.ArgvSHA256, argv) {
		return nil, errf("bad_request", "argv_sha256 does not match argv")
	}
	bind, err := InspectExec(a.Argv, a.Cwd, d.Cfg.AgentUID)
	if err != nil {
		return nil, err
	}
	if err := bind.Matches(a.Expect); err != nil {
		return nil, err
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
	d.approvals[tokenKey(tok)] = &approval{labels: canonLabels(a.Labels), argv: argv, bind: bind.Digest,
		expires: now.Add(time.Duration(ttl) * time.Second)}
	return map[string]any{"approval_token": tok}, nil
}

// checkArgv bounds a command line.
func checkArgv(argv []string) error {
	if len(argv) == 0 || len(argv) > 128 {
		return errf("bad_request", "a command of 1 to 128 words is required")
	}
	total := 0
	for _, s := range argv {
		total += len(s)
		if len(s) > 8192 || total > 64<<10 || strings.ContainsRune(s, 0) {
			return errf("bad_request", "the command is too long or has a NUL byte")
		}
	}
	return nil
}

// consumeApproval validates and burns a token. Any lookup of a known token consumes it.
func (d *Daemon) consumeApproval(tok string, labels []string, argv, bind string) error {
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
	if subtle.ConstantTimeCompare([]byte(ap.bind), []byte(bind)) != 1 {
		return errf("approval_invalid", "the executable, its script, or the working directory changed since the user approved")
	}
	return nil
}

// collectEnv builds the environment variables (and redaction markers) for the labelled items. The values never
// leave the daemon: only exec_run uses them, to start the approved child.
func (d *Daemon) collectEnv(labels []string) (env, refs map[string]string, err error) {
	env, refs = map[string]string{}, map[string]string{}
	for _, l := range labels {
		it, err := d.pickItem(l, "login", "env")
		if err != nil {
			return nil, nil, err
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
	return env, refs, nil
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
