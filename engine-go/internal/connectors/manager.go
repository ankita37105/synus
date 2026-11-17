package connectors

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Config configures a Manager.
type Config struct {
	// PublicURL is the externally reachable hub URL; the OAuth redirect URI is
	// PublicURL + CallbackPath.
	PublicURL                          string
	GoogleClientID, GoogleClientSecret string
	GitHubClientID, GitHubClientSecret string
	// AllowPrivate lifts the SSRF guard for MCP/discovery URLs
	// (SYNUS_ALLOW_PRIVATE_HOSTS=1, dev and tests only).
	AllowPrivate bool
	// HTTPClient is used for provider (Google/GitHub) calls; default has a 15s timeout.
	HTTPClient *http.Client
	// Google/GitHub override the provider endpoints (tests).
	Google, GitHub *Endpoints
	// CatalogPath optionally points at catalog.json (default: SYNUS_CATALOG_PATH
	// is resolved by the caller; empty uses well-known locations, then the embedded copy).
	CatalogPath string
	Now         func() time.Time
}

// CallbackPath is the OAuth redirect path on the hub.
const CallbackPath = "/api/connectors/oauth/callback"

const (
	pendingTTL  = PendingTTL
	refreshSkew = 60 * time.Second
	maxBody     = 2 << 20
)

// FlowError is an error with a stable, user-presentable code (used for the
// ?error=<code> redirect and API error bodies).
type FlowError struct {
	Code string
	Msg  string
}

func (e *FlowError) Error() string { return e.Msg }

func flowErr(code, format string, a ...any) *FlowError {
	return &FlowError{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// ErrLabelTaken means another connector of the user already uses the label.
var ErrLabelTaken = errors.New("connectors: label already in use")

// Availability is one entry of GET /api/connectors `available`.
type Availability struct {
	Type            string   `json:"type"`
	Enabled         bool     `json:"enabled"`
	ScopesAvailable []string `json:"scopes_available"`
}

// StartInput starts an OAuth flow.
type StartInput struct {
	Type      string
	Scopes    []string
	Label     string
	MCPURL    string // type mcp
	CatalogID string
	// Binding is the random per-browser nonce the HTTP layer keeps in an
	// HttpOnly cookie. Its hash is stored with the state and the callback
	// must present the same nonce, so an authorization URL started by one
	// browser cannot be completed by another (connected-account CSRF).
	Binding string
}

// CallbackInput is what the OAuth redirect delivers back to the hub.
type CallbackInput struct {
	State, Code, Error string
	// Iss is the RFC 9207 "iss" authorization response parameter.
	Iss string
	// Binding is the browser nonce cookie presented on the callback request.
	Binding string
	// SessionUser is the user of a valid session cookie on the callback
	// request, when the browser sent one ("" otherwise).
	SessionUser string
}

// minBindingLen is the shortest accepted browser binding nonce.
const minBindingLen = 32

// Manager implements Service plus everything the HTTP layer needs.
type Manager struct {
	st     Store
	master []byte
	sealer Sealer  // wraps/unwraps blobs (legacy master, keyd, or keyd's own)
	kd     Custody // non-nil: hub mode, no key and no refresh tokens in this process
	tcache tokenCache
	cfg    Config
	now    func() time.Time

	google, github *provider
	hc             *http.Client // provider endpoints
	gc             *http.Client // user-controlled destinations (SSRF guarded)

	locks sync.Map // connector id -> *sync.Mutex

	cat catalogCache
}

var _ Service = (*Manager)(nil)

// New builds a Manager. master is the hub master key (>= 16 bytes).
func New(st Store, master []byte, cfg Config) (*Manager, error) {
	if len(master) < 16 {
		return nil, errors.New("connectors: master key too short")
	}
	m := &Manager{master: append([]byte(nil), master...)}
	m.sealer = legacySealer{master: m.master}
	return m.init(st, cfg)
}

// NewWithCustody builds a hub-mode Manager: the process holds no master key;
// keyd (kd) wraps/unwraps blobs and mints access tokens.
func NewWithCustody(st Store, kd Custody, cfg Config) (*Manager, error) {
	if kd == nil {
		return nil, errors.New("connectors: nil custody")
	}
	return (&Manager{sealer: kd, kd: kd}).init(st, cfg)
}

// NewCustodian builds the Manager that runs inside keyd, sealing with keyd's
// own sealer. It is never exposed to users directly.
func NewCustodian(st Store, sealer Sealer, cfg Config) (*Manager, error) {
	if sealer == nil {
		return nil, errors.New("connectors: nil sealer")
	}
	return (&Manager{sealer: sealer}).init(st, cfg)
}

func (m *Manager) init(st Store, cfg Config) (*Manager, error) {
	if st == nil {
		return nil, errors.New("connectors: nil store")
	}
	m.st, m.cfg, m.now = st, cfg, cfg.Now
	if m.now == nil {
		m.now = time.Now
	}
	m.cfg.PublicURL = strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/")
	m.google = googleProvider(cfg.GoogleClientID, cfg.GoogleClientSecret, cfg.Google)
	m.github = githubProvider(cfg.GitHubClientID, cfg.GitHubClientSecret, cfg.GitHub)
	m.hc = cfg.HTTPClient
	if m.hc == nil {
		m.hc = &http.Client{Timeout: 15 * time.Second, CheckRedirect: guardedRedirect(cfg.AllowPrivate)}
	}
	m.gc = guardedClient(cfg.AllowPrivate, 20*time.Second)
	m.cat.path = cfg.CatalogPath
	return m, nil
}

// HTTPClient returns the SSRF-guarded client for talking to MCP servers.
func (m *Manager) HTTPClient() *http.Client { return m.gc }

// Available lists connector types and whether the hub can offer them.
func (m *Manager) Available() []Availability {
	return []Availability{
		{Type: TypeGoogle, Enabled: m.google.enabled() && m.cfg.PublicURL != "", ScopesAvailable: m.google.scopeNames()},
		{Type: TypeGitHub, Enabled: m.github.enabled() && m.cfg.PublicURL != "", ScopesAvailable: m.github.scopeNames()},
		{Type: TypeMCP, Enabled: true, ScopesAvailable: []string{}},
	}
}

func (m *Manager) redirectURI() string { return m.cfg.PublicURL + CallbackPath }

// lockFor returns the in-process mutex of a connector. Entries are never
// removed: dropping one while it is held would let a later caller create a
// second mutex and run a concurrent refresh.
func (m *Manager) lockFor(id string) *sync.Mutex {
	v, _ := m.locks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// lockConnector serializes refresh, reconnect and delete of one connector:
// always the in-process mutex and, when the store is shared by several hub
// replicas (RefreshLocker), a cross-process lock as well.
func (m *Manager) lockConnector(ctx context.Context, userID, id string) (func(), error) {
	mu := m.lockFor(id)
	mu.Lock()
	rl, ok := m.st.(RefreshLocker)
	if !ok {
		return mu.Unlock, nil
	}
	unlock, err := rl.LockConnector(ctx, userID, id)
	if err != nil {
		mu.Unlock()
		return nil, fmt.Errorf("connectors: lock: %w", err)
	}
	return func() { unlock(); mu.Unlock() }, nil
}

// secretBlob is the encrypted per-connector payload.
type secretBlob struct {
	AccessToken  string    `json:"at,omitempty"`
	RefreshToken string    `json:"rt,omitempty"`
	Expiry       time.Time `json:"exp,omitempty"`
	MCPSecret    string    `json:"mcp_secret,omitempty"`
	// Env is the environment of a node_local (stdio) connector.
	Env map[string]string `json:"env,omitempty"`
	// OAuth MCP: how to refresh and revoke.
	ClientID     string `json:"cid,omitempty"`
	ClientSecret string `json:"cs,omitempty"`
	TokenURL     string `json:"tu,omitempty"`
	RevokeURL    string `json:"ru,omitempty"`
	Resource     string `json:"res,omitempty"`
}

func (m *Manager) sealJSON(ctx context.Context, purpose, userID, id string, v any, prev []byte) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	return m.sealer.Wrap(ctx, userID, purpose, id, b, prev)
}

// openJSON decrypts blob into v. upgrade is non-nil when the stored blob is in
// an old format and a re-encrypted copy should be stored.
func (m *Manager) openJSON(ctx context.Context, purpose, userID, id string, blob []byte, v any) (upgrade []byte, err error) {
	b, up, err := m.sealer.Unwrap(ctx, userID, purpose, id, blob)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	return up, json.Unmarshal(b, v)
}

func (m *Manager) load(ctx context.Context, userID, id string) (Record, secretBlob, error) {
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return Record{}, secretBlob{}, err
	}
	var sb secretBlob
	up, err := m.openJSON(ctx, PurposeConnector, userID, id, rec.Blob, &sb)
	if err != nil {
		return Record{}, secretBlob{}, err
	}
	if up != nil { // lazy migration to the current blob format (best effort CAS)
		next := rec
		next.Blob = up
		if m.st.UpdateConnector(ctx, next, rec.Blob) == nil {
			rec.Blob = up
		}
	}
	return rec, sb, nil
}

func (m *Manager) save(ctx context.Context, rec Record, sb secretBlob) error {
	return m.savePrev(ctx, rec, sb, nil)
}

func (m *Manager) savePrev(ctx context.Context, rec Record, sb secretBlob, prev []byte) error {
	blob, err := m.sealJSON(ctx, PurposeConnector, rec.UserID, rec.ID, sb, prev)
	if err != nil {
		return err
	}
	rec.Blob = blob
	rec.UpdatedAt = m.now().UTC()
	m.tcache.drop(rec.UserID, rec.ID)
	return m.st.PutConnector(ctx, rec)
}

// saveIf writes rec only if the stored row still has prevBlob (ErrNotFound
// when it was deleted or changed meanwhile). Never inserts.
func (m *Manager) saveIf(ctx context.Context, rec Record, sb secretBlob, prevBlob []byte) error {
	blob, err := m.sealJSON(ctx, PurposeConnector, rec.UserID, rec.ID, sb, prevBlob)
	if err != nil {
		return err
	}
	rec.Blob = blob
	rec.UpdatedAt = m.now().UTC()
	return m.st.UpdateConnector(ctx, rec, prevBlob)
}

// ---- Service ----

// List returns the user's connectors (never secrets).
func (m *Manager) List(ctx context.Context, userID string) ([]Connector, error) {
	recs, err := m.st.ListConnectors(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Connector, 0, len(recs))
	for _, r := range recs {
		c := r.Connector
		if c.Scopes == nil {
			c.Scopes = []string{}
		}
		c.Private = len(r.Blob) > 0 && r.Blob[0] == blobZK
		out = append(out, c)
	}
	return out, nil
}

// ByType lists the user's connectors of one type.
func (m *Manager) ByType(ctx context.Context, userID, typ string) ([]Connector, error) {
	all, err := m.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, c := range all {
		if c.Type == typ {
			out = append(out, c)
		}
	}
	return out, nil
}

func fresh(sb secretBlob, now time.Time) bool {
	return sb.AccessToken != "" && (sb.Expiry.IsZero() || sb.Expiry.After(now.Add(refreshSkew)))
}

// AccessToken returns a valid access token, refreshing it when it is about to
// expire. It works for google, github and mcp connectors with auth "oauth".
func (m *Manager) AccessToken(ctx context.Context, userID, id string) (Token, error) {
	if m.kd != nil {
		return m.hubToken(ctx, userID, id)
	}
	rec, sb, err := m.load(ctx, userID, id)
	if err != nil {
		return Token{}, err
	}
	if rec.Type == TypeMCP && rec.MCPAuth != AuthOAuth {
		return Token{}, ErrWrongType
	}
	tok := func(sb secretBlob, rec Record) Token {
		return Token{AccessToken: sb.AccessToken, Expiry: sb.Expiry, Scopes: append([]string(nil), rec.Scopes...), Account: rec.Account}
	}
	if fresh(sb, m.now()) {
		return tok(sb, rec), nil
	}
	unlock, err := m.lockConnector(ctx, userID, id)
	if err != nil {
		return Token{}, err
	}
	defer unlock()
	if rec, sb, err = m.load(ctx, userID, id); err != nil { // someone may have refreshed
		return Token{}, err
	}
	if fresh(sb, m.now()) {
		return tok(sb, rec), nil
	}
	if sb.RefreshToken == "" {
		m.setStatusIf(ctx, rec, StatusExpired)
		return Token{}, ErrExpired
	}
	nsb, err := m.refresh(ctx, rec, sb)
	if errors.Is(err, errInvalidGrant) {
		// Another replica or a reconnect may have rotated the refresh token
		// while we were waiting: use the newer row instead of expiring it.
		if cur, csb, lerr := m.load(ctx, userID, id); lerr == nil && !bytes.Equal(cur.Blob, rec.Blob) && fresh(csb, m.now()) {
			return tok(csb, cur), nil
		}
		m.setStatusIf(ctx, rec, StatusExpired)
		return Token{}, ErrExpired
	}
	if err != nil {
		return Token{}, err
	}
	rec.Status = StatusConnected
	if err := m.saveIf(ctx, rec, nsb, rec.Blob); err != nil {
		if !errors.Is(err, ErrNotFound) {
			return Token{}, err
		}
		cur, csb, lerr := m.load(ctx, userID, id)
		if errors.Is(lerr, ErrNotFound) {
			// Deleted while refreshing: never resurrect it; drop what we just got.
			rsb := nsb
			if rsb.RefreshToken == sb.RefreshToken { // not rotated: revoke only the new access token
				rsb.RefreshToken = ""
			}
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			m.revoke(rctx, rec, rsb)
			cancel()
			return Token{}, ErrNotFound
		}
		if lerr == nil && fresh(csb, m.now()) { // reconnected meanwhile: the new grant wins
			return tok(csb, cur), nil
		}
		return Token{}, errors.New("connectors: the connection changed while refreshing; try again")
	}
	return tok(nsb, rec), nil
}

// setStatus re-reads the row and updates only its status, conditionally on
// the blob it read: it never resurrects a deleted row or overwrites a blob
// that was refreshed or reconnected meanwhile.
func (m *Manager) setStatus(ctx context.Context, rec Record, status string) {
	cur, err := m.st.GetConnector(ctx, rec.UserID, rec.ID)
	if err != nil || cur.Status == status {
		return
	}
	m.writeStatus(ctx, cur, status)
}

// setStatusIf is setStatus that only applies while the row still holds the
// blob of rec (the caller's judgment, e.g. "this refresh token is dead", is
// about that version).
func (m *Manager) setStatusIf(ctx context.Context, rec Record, status string) {
	cur, err := m.st.GetConnector(ctx, rec.UserID, rec.ID)
	if err != nil || cur.Status == status || !bytes.Equal(cur.Blob, rec.Blob) {
		return
	}
	m.writeStatus(ctx, cur, status)
}

func (m *Manager) writeStatus(ctx context.Context, cur Record, status string) {
	prev := cur.Blob
	cur.Status = status
	cur.UpdatedAt = m.now().UTC()
	if err := m.st.UpdateConnector(ctx, cur, prev); err != nil && !errors.Is(err, ErrNotFound) {
		log.Printf("connectors: set status: %v", err)
	}
}

// errInvalidGrant means the token endpoint rejected the refresh token.
var errInvalidGrant = errors.New("connectors: refresh token rejected")

func (m *Manager) refresh(ctx context.Context, rec Record, sb secretBlob) (secretBlob, error) {
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {sb.RefreshToken}}
	var tokenURL string
	client := m.hc
	switch rec.Type {
	case TypeGoogle, TypeGitHub:
		p := m.providerFor(rec.Type)
		if p == nil || !p.enabled() {
			return sb, ErrDisabled
		}
		tokenURL = p.ep.Token
		form.Set("client_id", p.id)
		form.Set("client_secret", p.sec)
	case TypeMCP:
		tokenURL = sb.TokenURL
		client = m.gc
		form.Set("client_id", sb.ClientID)
		if sb.ClientSecret != "" {
			form.Set("client_secret", sb.ClientSecret)
		}
		if sb.Resource != "" {
			form.Set("resource", sb.Resource)
		}
	default:
		return sb, ErrWrongType
	}
	tr, status, err := m.postToken(ctx, client, tokenURL, form)
	if err != nil {
		return sb, fmt.Errorf("connectors: refresh: %w", err)
	}
	if tr.Error != "" || status >= 400 || tr.AccessToken == "" {
		if tr.Error == "invalid_grant" || tr.Error == "invalid_token" || status == http.StatusUnauthorized {
			return sb, errInvalidGrant
		}
		return sb, fmt.Errorf("connectors: refresh failed (http %d %s)", status, sanitizeOAuthCode(tr.Error))
	}
	sb.AccessToken = tr.AccessToken
	if tr.RefreshToken != "" {
		sb.RefreshToken = tr.RefreshToken
	}
	sb.Expiry = expiryFrom(tr, m.now())
	return sb, nil
}

func (m *Manager) providerFor(typ string) *provider {
	switch typ {
	case TypeGoogle:
		return m.google
	case TypeGitHub:
		return m.github
	}
	return nil
}

// MCPSecret returns the credential to present to an MCP connector: the stored
// secret (bearer/header), a refreshed OAuth access token (oauth) or "" (none).
func (m *Manager) MCPSecret(ctx context.Context, userID, id string) (string, error) {
	if m.kd != nil {
		return m.hubMCPSecret(ctx, userID, id)
	}
	rec, sb, err := m.load(ctx, userID, id)
	if err != nil {
		return "", err
	}
	if rec.Type != TypeMCP {
		return "", ErrWrongType
	}
	switch rec.MCPAuth {
	case AuthOAuth:
		t, err := m.AccessToken(ctx, userID, id)
		return t.AccessToken, err
	case AuthNone:
		return "", nil
	}
	return sb.MCPSecret, nil
}

// Audit records one connector call (never message bodies). Best effort.
func (m *Manager) Audit(ctx context.Context, userID, connectorID, tool, taskID string) {
	if err := m.st.AddAudit(ctx, AuditEntry{UserID: userID, ConnectorID: connectorID, Tool: tool, TaskID: taskID, At: m.now().UTC()}); err != nil {
		log.Printf("connectors: audit: %v", err)
	}
}

// ---- OAuth start / callback (google, github, mcp) ----

type pendingBlob struct {
	Type         string   `json:"type"`
	Label        string   `json:"label"`
	CatalogID    string   `json:"catalog_id,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	Verifier     string   `json:"v"`
	MCPURL       string   `json:"mcp_url,omitempty"`
	ClientID     string   `json:"cid,omitempty"`
	ClientSecret string   `json:"cs,omitempty"`
	TokenURL     string   `json:"tu,omitempty"`
	RevokeURL    string   `json:"ru,omitempty"`
	Resource     string   `json:"res,omitempty"`
	// Binding is the hash of the browser nonce that started the flow.
	Binding string `json:"b"`
	// Issuer is the validated authorization server issuer (MCP OAuth);
	// IssRequired is set when it advertises RFC 9207 iss responses.
	Issuer      string `json:"iss,omitempty"`
	IssRequired bool   `json:"iss_req,omitempty"`
}

func bindingHash(nonce string) string {
	h := sha256.Sum256([]byte("synus-oauth-binding:" + nonce))
	return hex.EncodeToString(h[:])
}

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		panic("connectors: crypto/rand: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func newID() string {
	b := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		panic("connectors: crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func stateKey(state string) string {
	h := sha256.Sum256([]byte(state))
	return hex.EncodeToString(h[:])
}

func pkceChallenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func cleanLabel(s, def string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		s = def
	}
	if s == "" || utf8.RuneCountInString(s) > 64 {
		return "", fmt.Errorf("%w: label must be 1-64 characters", ErrInvalidArgs)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: label has control characters", ErrInvalidArgs)
		}
	}
	return s, nil
}

// Start begins an OAuth flow and returns the provider authorization URL.
func (m *Manager) Start(ctx context.Context, userID string, in StartInput) (string, error) {
	if m.cfg.PublicURL == "" {
		return "", flowErr("public_url_required", "SYNUS_PUBLIC_URL must be set to connect accounts")
	}
	if len(in.Binding) < minBindingLen {
		return "", fmt.Errorf("%w: missing browser binding", ErrInvalidArgs)
	}
	if in.Type == TypeMCP {
		return m.startMCP(ctx, userID, in)
	}
	p := m.providerFor(in.Type)
	if p == nil {
		return "", fmt.Errorf("%w: unknown connector type", ErrInvalidArgs)
	}
	if !p.enabled() {
		return "", ErrDisabled
	}
	scopes, err := p.normalizeScopes(in.Scopes)
	if err != nil {
		return "", err
	}
	label, err := cleanLabel(in.Label, map[string]string{TypeGoogle: "Google", TypeGitHub: "GitHub"}[in.Type])
	if err != nil {
		return "", err
	}
	verifier := randToken(32)
	state := randToken(32)
	pb := pendingBlob{Type: in.Type, Label: label, Scopes: scopes, Verifier: verifier, Binding: bindingHash(in.Binding)}
	if err := m.putPending(ctx, userID, state, pb); err != nil {
		return "", err
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {p.id},
		"redirect_uri":          {m.redirectURI()},
		"scope":                 {p.oauthScopes(scopes)},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	if in.Type == TypeGoogle {
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
	}
	return withQuery(p.ep.Auth, q), nil
}

func withQuery(base string, q url.Values) string {
	u, err := url.Parse(base)
	if err != nil {
		return base + "?" + q.Encode()
	}
	existing := u.Query()
	for k, v := range q {
		existing[k] = v
	}
	u.RawQuery = existing.Encode()
	return u.String()
}

func (m *Manager) putPending(ctx context.Context, userID, state string, pb pendingBlob) error {
	key := stateKey(state)
	blob, err := m.sealJSON(ctx, PurposeConnectorPending, userID, "pending:"+key, pb, nil)
	if err != nil {
		return err
	}
	return m.st.PutPending(ctx, Pending{Key: key, UserID: userID, Blob: blob, ExpiresAt: m.now().Add(pendingTTL).UTC()})
}

// Callback finishes an OAuth flow. It returns the connector type on success;
// failures are *FlowError with a code suitable for ?error=<code>. The state
// is consumed even when the browser binding does not match, so a leaked
// authorization URL cannot be retried.
func (m *Manager) Callback(ctx context.Context, in CallbackInput) (string, error) {
	if in.State == "" {
		return "", flowErr("invalid_state", "missing state")
	}
	key := stateKey(in.State)
	pend, err := m.st.TakePending(ctx, key, m.now())
	if err != nil {
		return "", flowErr("invalid_state", "unknown or expired state")
	}
	var pb pendingBlob
	if _, err := m.openJSON(ctx, PurposeConnectorPending, pend.UserID, "pending:"+key, pend.Blob, &pb); err != nil {
		return "", flowErr("invalid_state", "unknown or expired state")
	}
	if pb.Binding == "" || len(in.Binding) < minBindingLen ||
		subtle.ConstantTimeCompare([]byte(bindingHash(in.Binding)), []byte(pb.Binding)) != 1 ||
		(in.SessionUser != "" && in.SessionUser != pend.UserID) {
		return pb.Type, flowErr("session_mismatch", "this sign-in was started from another browser session; start it again from Settings")
	}
	if pb.Issuer != "" { // RFC 9207 mix-up defence (MCP authorization servers)
		if (in.Iss == "" && pb.IssRequired) || (in.Iss != "" && strings.TrimRight(in.Iss, "/") != strings.TrimRight(pb.Issuer, "/")) {
			return pb.Type, flowErr("issuer_mismatch", "the response did not come from the expected authorization server")
		}
	}
	if in.Error != "" {
		if in.Error == "access_denied" {
			return pb.Type, flowErr("access_denied", "access was denied")
		}
		return pb.Type, flowErr("provider_error", "the provider reported an error")
	}
	if in.Code == "" {
		return pb.Type, flowErr("invalid_request", "missing code")
	}
	if err := m.complete(ctx, pend.UserID, pb, in.Code); err != nil {
		var fe *FlowError
		if errors.As(err, &fe) {
			return pb.Type, fe
		}
		log.Printf("connectors: callback (%s): %v", pb.Type, err)
		return pb.Type, flowErr("exchange_failed", "could not complete the connection")
	}
	return pb.Type, nil
}

func (m *Manager) complete(ctx context.Context, userID string, pb pendingBlob, code string) error {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {m.redirectURI()},
		"code_verifier": {pb.Verifier},
	}
	client := m.hc
	var tokenURL string
	var p *provider
	sb := secretBlob{}
	switch pb.Type {
	case TypeGoogle, TypeGitHub:
		p = m.providerFor(pb.Type)
		if p == nil || !p.enabled() {
			return flowErr("provider_disabled", "provider is not enabled")
		}
		tokenURL = p.ep.Token
		form.Set("client_id", p.id)
		form.Set("client_secret", p.sec)
	case TypeMCP:
		client = m.gc
		tokenURL = pb.TokenURL
		form.Set("client_id", pb.ClientID)
		if pb.ClientSecret != "" {
			form.Set("client_secret", pb.ClientSecret)
		}
		if pb.Resource != "" {
			form.Set("resource", pb.Resource)
		}
		sb.ClientID, sb.ClientSecret, sb.TokenURL, sb.RevokeURL, sb.Resource = pb.ClientID, pb.ClientSecret, pb.TokenURL, pb.RevokeURL, pb.Resource
	default:
		return flowErr("invalid_state", "bad flow")
	}
	tr, status, err := m.postToken(ctx, client, tokenURL, form)
	if err != nil {
		return fmt.Errorf("token exchange: %w", err)
	}
	if tr.Error != "" || status >= 400 || tr.AccessToken == "" {
		return flowErr("exchange_failed", "the provider rejected the authorization code (%s)", sanitizeOAuthCode(tr.Error))
	}
	sb.AccessToken, sb.RefreshToken = tr.AccessToken, tr.RefreshToken
	sb.Expiry = expiryFrom(tr, m.now())

	rec := Record{Connector: Connector{
		UserID: userID, Type: pb.Type, Label: pb.Label, Status: StatusConnected,
		CatalogID: pb.CatalogID, CreatedAt: m.now().UTC(),
	}}
	if p != nil {
		rec.Scopes = p.grantedNames(tr.Scope, pb.Scopes)
		rec.Account = m.fetchAccount(ctx, p, tr.AccessToken)
	} else {
		rec.MCPURL, rec.MCPAuth = pb.MCPURL, AuthOAuth
		rec.Scopes = strings.Fields(tr.Scope)
		if u, err := url.Parse(pb.MCPURL); err == nil {
			rec.Account = u.Host
		}
	}
	if rec.Scopes == nil {
		rec.Scopes = []string{}
	}

	var prev []byte
	// Reconnecting the same account/server replaces the old record.
	existing, err := m.st.ListConnectors(ctx, userID)
	if err != nil {
		return err
	}
	for _, e := range existing {
		same := e.Type == rec.Type && ((rec.Type == TypeMCP && e.MCPURL == rec.MCPURL) || (rec.Type != TypeMCP && rec.Account != "" && e.Account == rec.Account))
		if same {
			// Replacing an existing row: serialize with refresh/delete of it so
			// an in-flight refresh cannot overwrite the new grant (its
			// conditional write fails once our blob is stored).
			unlock, err := m.lockConnector(ctx, userID, e.ID)
			if err != nil {
				return err
			}
			defer unlock()
			if cur, err := m.st.GetConnector(ctx, userID, e.ID); err == nil {
				e = cur
			}
			rec.ID, rec.CreatedAt = e.ID, e.CreatedAt
			if rec.Label == "" {
				rec.Label = e.Label
			}
			prev = e.Blob                             // keyd/legacy: a reconnect keeps the old refresh token when none came back
			if sb.RefreshToken == "" && m.kd == nil { // Google only returns it on first consent
				var old secretBlob
				if _, err := m.openJSON(ctx, PurposeConnector, userID, e.ID, e.Blob, &old); err == nil {
					sb.RefreshToken = old.RefreshToken
				}
			}
			break
		}
	}
	if rec.ID == "" {
		rec.ID = newID()
		if rec.Type == TypeMCP {
			if err := m.checkLabelFree(existing, rec.Label, ""); err != nil {
				return flowErr("label_taken", "a connector with this label already exists")
			}
		}
	}
	return m.savePrev(ctx, rec, sb, prev)
}

func (m *Manager) checkLabelFree(existing []Record, label, exceptID string) error {
	for _, e := range existing {
		if e.Type == TypeMCP && e.ID != exceptID && strings.EqualFold(e.Label, label) {
			return ErrLabelTaken
		}
	}
	return nil
}

// ---- token endpoint helpers ----

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    any    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
}

func expiryFrom(tr tokenResp, now time.Time) time.Time {
	var secs float64
	switch v := tr.ExpiresIn.(type) {
	case float64:
		secs = v
	case string:
		var f float64
		if _, err := fmt.Sscanf(v, "%g", &f); err == nil {
			secs = f
		}
	}
	if secs <= 0 {
		return time.Time{}
	}
	return now.Add(time.Duration(secs) * time.Second).UTC()
}

// sanitizeOAuthCode keeps only a short, safe error code from provider output.
func sanitizeOAuthCode(s string) string {
	if len(s) > 40 {
		return ""
	}
	for _, r := range s {
		if !(r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return ""
		}
	}
	return s
}

func (m *Manager) postToken(ctx context.Context, client *http.Client, tokenURL string, form url.Values) (tokenResp, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResp{}, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return tokenResp{}, 0, errors.New("request failed")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	var tr tokenResp
	if err := json.Unmarshal(body, &tr); err != nil {
		// GitHub may answer form-encoded when Accept is ignored.
		if q, qerr := url.ParseQuery(string(body)); qerr == nil && (q.Get("access_token") != "" || q.Get("error") != "") {
			tr = tokenResp{AccessToken: q.Get("access_token"), RefreshToken: q.Get("refresh_token"), Scope: q.Get("scope"), Error: q.Get("error")}
			if v := q.Get("expires_in"); v != "" {
				tr.ExpiresIn = v
			}
		} else if resp.StatusCode >= 400 {
			return tokenResp{Error: "http_error"}, resp.StatusCode, nil
		} else {
			return tokenResp{}, resp.StatusCode, errors.New("unreadable token response")
		}
	}
	return tr, resp.StatusCode, nil
}

func (m *Manager) fetchAccount(ctx context.Context, p *provider, access string) string {
	if p.ep.UserInfo == "" {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.ep.UserInfo, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "synus-hub")
	resp, err := m.hc.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var v struct {
		Email string `json:"email"`
		Login string `json:"login"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&v) != nil {
		return ""
	}
	if p.typ == TypeGitHub {
		return v.Login
	}
	return v.Email
}

// ---- read-only toggle ----

// SetReadOnly adds or removes the "read_only" scope on an MCP connector, which
// makes the hub expose only its non-side-effect tools. It returns the updated
// connector. The secret blob is untouched, and the blob-versioned update means a
// concurrent refresh or delete cannot be clobbered.
func (m *Manager) SetReadOnly(ctx context.Context, userID, id string, on bool) (Connector, error) {
	if _, err := m.st.GetConnector(ctx, userID, id); err != nil {
		return Connector{}, err
	}
	unlock, err := m.lockConnector(ctx, userID, id)
	if err != nil {
		return Connector{}, err
	}
	defer unlock()
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return Connector{}, err
	}
	if rec.Type != TypeMCP {
		return Connector{}, flowErr("read_only_unsupported", "read-only mode is only available for MCP connectors")
	}
	scopes := make([]string, 0, len(rec.Scopes)+1)
	for _, sc := range rec.Scopes {
		if sc != "read_only" && sc != "readonly" {
			scopes = append(scopes, sc)
		}
	}
	if on {
		scopes = append(scopes, "read_only")
	}
	rec.Scopes = scopes
	if err := m.st.UpdateConnector(ctx, rec, rec.Blob); err != nil {
		return Connector{}, err
	}
	return rec.Connector, nil
}

// ---- delete / test ----

// Delete revokes the grant at the provider when possible (best effort) and
// removes the connector and its tokens.
func (m *Manager) Delete(ctx context.Context, userID, id string) error {
	if _, err := m.st.GetConnector(ctx, userID, id); err != nil {
		return err // never create lock entries for ids the user does not own
	}
	// Serialize with refreshes so a refresh cannot finish after the delete
	// and write the tokens back.
	unlock, err := m.lockConnector(ctx, userID, id)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return err
	}
	if m.kd != nil {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = m.kd.Revoke(rctx, userID, id) // best effort, like the provider revoke itself
		cancel()
	} else {
		var sb secretBlob
		if _, err := m.openJSON(ctx, PurposeConnector, userID, id, rec.Blob, &sb); err == nil {
			rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			m.revoke(rctx, rec, sb)
			cancel()
		}
	}
	m.tcache.drop(userID, id)
	return m.st.DeleteConnector(ctx, userID, id)
}

func (m *Manager) revoke(ctx context.Context, rec Record, sb secretBlob) {
	switch rec.Type {
	case TypeGoogle:
		p := m.google
		tok := sb.RefreshToken
		if tok == "" {
			tok = sb.AccessToken
		}
		if p.ep.Revoke == "" || tok == "" {
			return
		}
		m.doRevoke(ctx, m.hc, http.MethodPost, p.ep.Revoke, url.Values{"token": {tok}}.Encode(),
			"application/x-www-form-urlencoded", "", "")
	case TypeGitHub:
		p := m.github
		if !p.enabled() || sb.AccessToken == "" {
			return
		}
		body, _ := json.Marshal(map[string]string{"access_token": sb.AccessToken})
		m.doRevoke(ctx, m.hc, http.MethodDelete, strings.ReplaceAll(p.ep.Revoke, "{client_id}", url.PathEscape(p.id)),
			string(body), "application/json", p.id, p.sec)
	case TypeMCP:
		if rec.MCPAuth != AuthOAuth || sb.RevokeURL == "" {
			return
		}
		tok := sb.RefreshToken
		if tok == "" {
			tok = sb.AccessToken
		}
		f := url.Values{"token": {tok}, "client_id": {sb.ClientID}}
		if sb.ClientSecret != "" {
			f.Set("client_secret", sb.ClientSecret)
		}
		m.doRevoke(ctx, m.gc, http.MethodPost, sb.RevokeURL, f.Encode(), "application/x-www-form-urlencoded", "", "")
	}
}

func (m *Manager) doRevoke(ctx context.Context, c *http.Client, method, u, body, ctype, basicUser, basicPass string) {
	req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Accept", "application/vnd.github+json, application/json")
	req.Header.Set("User-Agent", "synus-hub")
	if basicUser != "" {
		req.SetBasicAuth(basicUser, basicPass)
	}
	resp, err := c.Do(req)
	if err != nil {
		log.Printf("connectors: revoke: request failed")
		return
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
}

// TestResult is the outcome of POST /api/connectors/{id}/test.
type TestResult struct {
	OK    bool     `json:"ok"`
	Tools []string `json:"tools"`
	Error string   `json:"error,omitempty"`
}

// Test checks that the connector still works and lists the tools it provides.
func (m *Manager) Test(ctx context.Context, userID, id string) (TestResult, error) {
	ctx = WithUse(ctx, Use{Tool: "connector_test", Purpose: "connector_test"})
	rec, err := m.st.GetConnector(ctx, userID, id)
	if err != nil {
		return TestResult{}, err
	}
	res := TestResult{Tools: []string{}}
	switch rec.Type {
	case TypeGoogle, TypeGitHub:
		tok, err := m.AccessToken(ctx, userID, id)
		if err != nil {
			if errors.Is(err, ErrExpired) {
				res.Error = "the connection expired; reconnect it"
				return res, nil
			}
			res.Error = "could not get an access token"
			return res, nil
		}
		if m.fetchAccount(ctx, m.providerFor(rec.Type), tok.AccessToken) == "" {
			res.Error = "the provider did not accept the token"
			m.setStatus(ctx, rec, StatusError)
			return res, nil
		}
		res.OK, res.Tools = true, ToolsForScopes(rec.Type, rec.Scopes)
	case TypeMCP:
		secret, err := m.MCPSecret(ctx, userID, id)
		if err != nil {
			if errors.Is(err, ErrExpired) {
				res.Error = "the connection expired; reconnect it"
			} else {
				res.Error = "could not get credentials"
			}
			return res, nil
		}
		names, err := m.ListMCPTools(ctx, rec.MCPURL, rec.MCPAuth, rec.MCPHeader, secret)
		if err != nil {
			res.Error = err.Error()
			m.setStatus(ctx, rec, StatusError)
			return res, nil
		}
		res.OK, res.Tools = true, names
	case TypeNodeMCP:
		res.Error = "this connector runs on your server; the hub cannot test it from here"
	}
	if res.OK {
		m.setStatus(ctx, rec, StatusConnected)
	}
	return res, nil
}
