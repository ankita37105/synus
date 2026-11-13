package link

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Privileged operations (decision 1: scoped root broker, mandatory approval, no full-sudo mode).
//
// The agent never gets root. When it needs a system change (install a package, restart nginx, open a
// port) it asks synus-link; the link validates the request against the same allowlist the root broker
// enforces (deploy/node/broker/synus-broker), holds it, and sends an approval card to chat
// (approval_request kind "privileged", choices once/deny only). Only when the user answers "once" does
// the link write a single-use grant bound to the sha256 of the exact request and queue the request in
// /var/spool/synus-broker. The broker re-checks everything and refuses a request without a matching grant,
// so nothing runs without an approval even if this code were bypassed.

// PrivMaxData is the largest data payload (file and nginx site content).
const PrivMaxData = 1 << 20

const (
	privPendingTTL = 15 * time.Minute // how long an unanswered card stays valid
	privGrantTTL   = 10 * time.Minute // grant lifetime once approved (the broker caps it at 1 hour)
	privMaxArgs    = 32
	privMaxPending = 32
)

// Errors of the privileged path.
var (
	ErrPrivVerbNotAllowed = errors.New("that operation is not on the privileged allowlist")
	ErrPrivBadArgs        = errors.New("invalid arguments for the privileged operation")
	ErrPrivChoice         = errors.New("root actions can only be approved once or denied")
	ErrPrivDenied         = errors.New("the user denied the privileged operation")
	ErrPrivUnknown        = errors.New("no such pending privileged request (expired, answered or never made)")
	ErrPrivTooMany        = errors.New("too many privileged requests are waiting for approval")
)

// PrivRequest is one root operation. Data is non-nil for verbs that carry content (file.write,
// nginx.site), including empty content.
type PrivRequest struct {
	Verb string
	Args []string
	Data []byte
}

func badArgs(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPrivBadArgs, fmt.Sprintf(format, a...))
}

var (
	privPkgRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,99}$`)
	privDomainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	privEmailRe  = regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}$`)
	privSiteRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,62}$`)
	privPortRe   = regexp.MustCompile(`^[0-9]{1,5}$`)
	privPathRe   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}(/[A-Za-z0-9_][A-Za-z0-9._-]{0,99}){0,7}$`)
	privIDRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{7,63}$`)
	privRefBad   = regexp.MustCompile(`[^A-Za-z0-9._:-]`)
	privManaged  = regexp.MustCompile(`^synus-managed-[a-z0-9][a-z0-9-]{0,62}\.service$`)
	privPHPFPM   = regexp.MustCompile(`^php[0-9]+\.[0-9]+-fpm\.service$`)
	privPGMain   = regexp.MustCompile(`^postgresql@[0-9]+-main\.service$`)
)

var privAllowedUnits = map[string]bool{
	"nginx.service": true, "apache2.service": true, "caddy.service": true, "postgresql.service": true,
	"redis-server.service": true, "redis.service": true, "valkey-server.service": true,
	"mariadb.service": true, "mysql.service": true, "memcached.service": true, "mongod.service": true,
	"fail2ban.service": true, "certbot.timer": true,
}

var privProtectedPkgs = map[string]bool{
	"apt": true, "dpkg": true, "bash": true, "dash": true, "coreutils": true, "systemd": true,
	"systemd-sysv": true, "init": true, "libc6": true, "login": true, "passwd": true, "sudo": true,
	"openssh-server": true, "openssh-client": true, "ufw": true, "util-linux": true, "base-files": true,
	"ca-certificates": true, "curl": true, "tar": true, "gzip": true,
}

func privProtectedPkg(p string) bool {
	for _, pre := range []string{"linux-image-", "linux-generic", "linux-headers-", "systemd-", "libsystemd"} {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return privProtectedPkgs[p]
}

func privUnitAllowed(u string) bool {
	return privAllowedUnits[u] || privManaged.MatchString(u) || privPHPFPM.MatchString(u) || privPGMain.MatchString(u)
}

func privValidPort(s string) (int, bool) {
	if !privPortRe.MatchString(s) {
		return 0, false
	}
	n, _ := strconv.Atoi(s)
	return n, n >= 1 && n <= 65535
}

func privValidDomain(s string) bool { return len(s) <= 253 && privDomainRe.MatchString(s) }

func privValidManagedPath(p string) bool {
	if len(p) > 255 || !privPathRe.MatchString(p) {
		return false
	}
	for _, c := range strings.Split(p, "/") {
		if strings.HasPrefix(c, ".") {
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// PrivMaxCardData is the largest content the approval card can show in full. Anything the user
// cannot read before approving is refused, so a hostile tail cannot hide past a truncated preview.
const PrivMaxCardData = 4096

// privDeceptiveRune reports characters that can disguise text on a card: bidi overrides and isolates,
// directional marks, and C0/C1 controls other than the listed allowed ones.
func privDeceptiveRune(r rune, allowed ...rune) bool {
	for _, a := range allowed {
		if r == a {
			return false
		}
	}
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f:
		return true
	}
	return false
}

func privDeceptive(s string, allowed ...rune) bool {
	for _, r := range s {
		if privDeceptiveRune(r, allowed...) {
			return true
		}
	}
	return false
}

// ValidatePrivRequest applies the broker's allowlist. It returns ErrPrivVerbNotAllowed for an unknown
// verb and an error wrapping ErrPrivBadArgs for bad arguments.
func ValidatePrivRequest(r PrivRequest) error {
	switch r.Verb {
	case "apt.install", "apt.remove", "apt.update",
		"systemctl.start", "systemctl.stop", "systemctl.restart", "systemctl.enable", "systemctl.status",
		"nginx.site", "nginx.site_remove", "certbot.cert", "ufw.allow", "ufw.deny", "file.write", "file.remove":
	default:
		return ErrPrivVerbNotAllowed
	}
	if len(r.Args) > privMaxArgs {
		return badArgs("more than %d arguments", privMaxArgs)
	}
	for _, a := range r.Args {
		if hasControl(a) || privDeceptive(a) {
			return badArgs("control or bidirectional-override characters in an argument")
		}
	}
	if len(r.Data) > PrivMaxData {
		return badArgs("data is larger than 1 MiB")
	}
	if len(r.Data) > PrivMaxCardData {
		return badArgs("content is %d bytes; the approval card shows at most %d bytes so the user can read all of it. Split it into smaller files (for nginx, use include files) or shorten it", len(r.Data), PrivMaxCardData)
	}
	if r.Data != nil {
		if !utf8.Valid(r.Data) {
			return badArgs("content must be valid UTF-8 text")
		}
		if privDeceptive(string(r.Data), '\n', '\t') {
			return badArgs("content has control characters (only newline and tab are allowed) or bidirectional-override characters")
		}
	}
	wantsData := r.Verb == "nginx.site" || r.Verb == "file.write"
	if wantsData && r.Data == nil {
		return badArgs("%s needs content", r.Verb)
	}
	if !wantsData && r.Data != nil {
		return badArgs("%s takes no data", r.Verb)
	}
	a := r.Args
	switch r.Verb {
	case "apt.update":
		if len(a) != 0 {
			return badArgs("apt.update takes no arguments")
		}
	case "apt.install", "apt.remove":
		if len(a) == 0 {
			return badArgs("%s needs at least one package", r.Verb)
		}
		for _, p := range a {
			if !privPkgRe.MatchString(p) {
				return badArgs("invalid package name %q", p)
			}
			if r.Verb == "apt.remove" && privProtectedPkg(p) {
				return badArgs("refusing to remove %s", p)
			}
		}
	case "systemctl.start", "systemctl.stop", "systemctl.restart", "systemctl.enable", "systemctl.status":
		if len(a) != 1 {
			return badArgs("%s needs exactly one unit", r.Verb)
		}
		if !privUnitAllowed(a[0]) {
			return badArgs("unit %q is not on the allowlist", a[0])
		}
	case "nginx.site", "nginx.site_remove":
		if len(a) != 1 || !privSiteRe.MatchString(a[0]) || strings.Contains(a[0], "..") {
			return badArgs("%s needs one valid site name", r.Verb)
		}
	case "certbot.cert":
		if len(a) < 1 || len(a) > 2 || !privValidDomain(a[0]) {
			return badArgs("certbot.cert needs a domain and an optional email")
		}
		if len(a) == 2 {
			at := strings.LastIndex(a[1], "@")
			if at < 1 || !privEmailRe.MatchString(a[1][:at]) || !privValidDomain(a[1][at+1:]) {
				return badArgs("invalid email")
			}
		}
	case "ufw.allow", "ufw.deny":
		if len(a) < 1 || len(a) > 2 {
			return badArgs("%s needs a port and an optional tcp|udp", r.Verb)
		}
		port, ok := privValidPort(a[0])
		if !ok {
			return badArgs("invalid port %q", a[0])
		}
		if len(a) == 2 && a[1] != "tcp" && a[1] != "udp" {
			return badArgs("protocol must be tcp or udp")
		}
		if r.Verb == "ufw.deny" && port == 22 {
			return badArgs("refusing to block SSH (port 22)")
		}
	case "file.write":
		if len(a) < 1 || len(a) > 2 || !privValidManagedPath(a[0]) {
			return badArgs("file.write needs a path under /etc/synus-managed and an optional mode")
		}
		if len(a) == 2 && a[1] != "0644" && a[1] != "0640" && a[1] != "0600" {
			return badArgs("mode must be 0644, 0640 or 0600")
		}
	case "file.remove":
		if len(a) != 1 || !privValidManagedPath(a[0]) {
			return badArgs("file.remove needs a path under /etc/synus-managed")
		}
	}
	return nil
}

// privCanonical is the request as the broker hashes it: every line before the approval line.
func privCanonical(id string, r PrivRequest) []byte {
	var b strings.Builder
	b.WriteString("synus-broker-request v1\nid=" + id + "\nverb=" + r.Verb + "\n")
	for _, a := range r.Args {
		b.WriteString("arg=" + a + "\n")
	}
	if r.Data != nil {
		b.WriteString("data=" + base64.StdEncoding.EncodeToString(r.Data) + "\n")
	}
	return []byte(b.String())
}

func privSummary(r PrivRequest) string {
	j := strings.Join(r.Args, " ")
	switch r.Verb {
	case "apt.install":
		return "Install system packages as root: " + j
	case "apt.remove":
		return "Remove system packages as root: " + j
	case "apt.update":
		return "Refresh the system package lists as root"
	case "nginx.site":
		return "Write and enable the nginx site " + j + " as root"
	case "nginx.site_remove":
		return "Remove the nginx site " + j + " as root"
	case "certbot.cert":
		return "Get a TLS certificate with certbot as root: " + j
	case "ufw.allow":
		return "Open firewall port " + j + " as root"
	case "ufw.deny":
		return "Block firewall port " + j + " as root"
	case "file.write":
		return "Write /etc/synus-managed/" + r.Args[0] + " as root"
	case "file.remove":
		return "Remove /etc/synus-managed/" + r.Args[0] + " as root"
	}
	if strings.HasPrefix(r.Verb, "systemctl.") {
		return "Run systemctl " + strings.TrimPrefix(r.Verb, "systemctl.") + " " + j + " as root"
	}
	return r.Verb + " " + j
}

// PrivPending is a validated request waiting for the user's answer.
type PrivPending struct {
	ID      string
	Summary string
	Request PrivRequest
	body    []byte
	expires time.Time
}

// Digest is the sha256 (hex) of the canonical request; the grant is bound to it.
func (p *PrivPending) Digest() string {
	sum := sha256.Sum256(p.body)
	return hex.EncodeToString(sum[:])
}

// Action is the approval-card payload for this request.
func (p *PrivPending) Action() *PrivilegedAction {
	a := &PrivilegedAction{Verb: p.Request.Verb, Args: p.Request.Args}
	if strings.HasPrefix(p.Request.Verb, "file.") && len(p.Request.Args) > 0 {
		a.Path = "/etc/synus-managed/" + p.Request.Args[0]
	}
	if p.Request.Data != nil {
		// Prepare refuses content larger than PrivMaxCardData, so this is always the complete content.
		a.Detail = string(p.Request.Data)
		a.Size = len(p.Request.Data)
		sum := sha256.Sum256(p.Request.Data)
		a.SHA256 = hex.EncodeToString(sum[:])
	}
	return a
}

// ApprovalRequest builds the approval_request event for approvalID (once/deny only).
func (p *PrivPending) ApprovalRequest(approvalID, source string) ApprovalRequest {
	return ApprovalRequest{ApprovalID: approvalID, Summary: p.Summary, Kind: ApprovalKindPrivileged,
		Choices: []string{ChoiceOnce, ChoiceDeny}, Privileged: p.Action(), Source: source,
		ExpiresAt: p.expires.Unix()}
}

// PrivResult is the broker's answer.
type PrivResult struct {
	ID, Status, Code, Message string
	Exit                      int
	Output                    string
}

// OK reports whether the operation ran and succeeded.
func (r PrivResult) OK() bool { return r.Status == "ok" }

// PrivBroker is the link's side of the spool.
type PrivBroker struct {
	Spool string
	Now   func() time.Time

	mu      sync.Mutex
	pending map[string]*PrivPending
}

// NewPrivBroker uses the spool directory (normally /var/spool/synus-broker).
func NewPrivBroker(spool string) *PrivBroker {
	return &PrivBroker{Spool: spool, Now: time.Now, pending: map[string]*PrivPending{}}
}

func (b *PrivBroker) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func randHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

// Prepare validates r and holds it until Resolve. Nothing is written to the spool.
func (b *PrivBroker) Prepare(r PrivRequest) (*PrivPending, error) {
	if err := ValidatePrivRequest(r); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for id, p := range b.pending {
		if now.After(p.expires) {
			delete(b.pending, id)
		}
	}
	if len(b.pending) >= privMaxPending {
		return nil, ErrPrivTooMany
	}
	id := "r" + randHex(8)
	p := &PrivPending{ID: id, Summary: privSummary(r), Request: r, body: privCanonical(id, r), expires: now.Add(privPendingTTL)}
	b.pending[id] = p
	return p, nil
}

// Resolve applies the user's answer. "once" writes the grant and queues the request; "deny" drops it
// (returning ErrPrivDenied); any other choice (session, always, ...) is refused and leaves it pending.
func (b *PrivBroker) Resolve(id, choice, ref string) error {
	b.mu.Lock()
	p, ok := b.pending[id]
	if ok && b.now().After(p.expires) {
		delete(b.pending, id)
		ok = false
	}
	if !ok {
		b.mu.Unlock()
		return ErrPrivUnknown
	}
	switch choice {
	case ChoiceDeny:
		delete(b.pending, id)
		b.mu.Unlock()
		return ErrPrivDenied
	case ChoiceOnce:
		delete(b.pending, id) // single use, whatever happens next
		b.mu.Unlock()
	default:
		b.mu.Unlock()
		return ErrPrivChoice
	}
	return b.queue(p, ref)
}

func (b *PrivBroker) queue(p *PrivPending, ref string) error {
	ref = privRefBad.ReplaceAllString(ref, "_")
	if ref == "" {
		ref = "approved"
	}
	if len(ref) > 128 {
		ref = ref[:128]
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	apr := base64.RawURLEncoding.EncodeToString(raw)
	grant := fmt.Sprintf("synus-broker-approval v1\nrequest_id=%s\nrequest_sha256=%s\nexpires=%d\nref=%s\n",
		p.ID, p.Digest(), b.now().Add(privGrantTTL).Unix(), ref)
	req := string(p.body) + "approval=" + apr + "\n"
	// The grant goes in first so the broker never sees a request without one.
	if err := b.stage("approvals", apr, grant); err != nil {
		return err
	}
	if err := b.stage("requests", p.ID+".req", req); err != nil {
		_ = os.Remove(filepath.Join(b.Spool, "approvals", apr))
		return err
	}
	return nil
}

// stage writes into new/ and renames into dir/name (the broker only sees complete files).
func (b *PrivBroker) stage(dir, name, content string) error {
	tmp := filepath.Join(b.Spool, "new", randHex(8)+".tmp")
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(b.Spool, dir, name)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Result reads the broker's answer; ok is false while there is none yet.
func (b *PrivBroker) Result(id string) (PrivResult, bool, error) {
	if !privIDRe.MatchString(id) {
		return PrivResult{}, false, fmt.Errorf("invalid request id %q", id)
	}
	raw, err := os.ReadFile(filepath.Join(b.Spool, "responses", id+".result"))
	if errors.Is(err, os.ErrNotExist) {
		return PrivResult{}, false, nil
	}
	if err != nil {
		return PrivResult{}, false, err
	}
	r := PrivResult{ID: id, Exit: -1}
	for i, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if i == 0 {
			if line != "synus-broker-result v1" {
				return PrivResult{}, false, errors.New("unknown broker result format")
			}
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "status":
			r.Status = v
		case "code":
			r.Code = v
		case "message":
			r.Message = v
		case "exit":
			r.Exit, _ = strconv.Atoi(v)
		}
	}
	if out, err := os.ReadFile(filepath.Join(b.Spool, "responses", id+".out")); err == nil {
		r.Output = string(out)
	}
	return r, true, nil
}

// Wait polls for the result until ctx ends.
func (b *PrivBroker) Wait(ctx context.Context, id string) (PrivResult, error) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		r, ok, err := b.Result(id)
		if err != nil {
			return PrivResult{}, err
		}
		if ok {
			return r, nil
		}
		select {
		case <-ctx.Done():
			return PrivResult{}, ctx.Err()
		case <-t.C:
		}
	}
}
