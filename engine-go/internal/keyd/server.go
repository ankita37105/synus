package keyd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/connectors"
)

// ErrNoDEK means the user has no (such) data key.
var ErrNoDEK = errors.New("keyd: no such data key")

// ErrLeaseMissing means a zero-knowledge connector has no active lease.
var ErrLeaseMissing = errors.New("keyd: lease missing")

var (
	errNotPrivate     = errors.New("keyd: connector is not in private mode")
	errAlreadyPrivate = errors.New("keyd: connector is already in private mode")
)

// ConnRef identifies a connector row.
type ConnRef struct{ UserID, ID string }

// DB is the narrow database handle keyd uses (KEYD.md 4.2 / 5): connector rows
// (read, and update of blob/status only), the user_deks and connector_use_log
// tables, a node ownership check and read-only counts.
type DB interface {
	GetConnector(ctx context.Context, userID, id string) (connectors.Record, error)
	UpdateConnector(ctx context.Context, r connectors.Record, prevBlob []byte) error

	ActiveUserDEK(ctx context.Context, userID string) (ver int, wrapped []byte, err error) // ErrNoDEK
	UserDEK(ctx context.Context, userID string, ver int) ([]byte, error)                   // ErrNoDEK
	// PutUserDEK inserts DEK version ver and makes it the active one. It
	// reports false (and changes nothing) when that version already exists or,
	// for ver 1, when the user already has an active key.
	PutUserDEK(ctx context.Context, userID string, ver int, wrapped []byte) (bool, error)
	CountUserDEKs(ctx context.Context) (int, error)

	CountV1Blobs(ctx context.Context) (int, error)
	ListV1Connectors(ctx context.Context, limit int) ([]ConnRef, error)
	NodeOwned(ctx context.Context, userID, nodeID string) (bool, error)

	AddUseLog(ctx context.Context, e UseLogEntry) error
	ListUseLog(ctx context.Context, userID, connectorID string, limit int) ([]UseLogEntry, error)
	PruneUseLog(ctx context.Context, before time.Time) (int64, error)
}

// LeaseRegistry is an optional extension of DB. When the DB implements it,
// private-connector leases are shared between hub replicas: the registry holds
// ONLY metadata (user, connector, expiry, source), never key material, so
// status, expiry and drop are consistent across replicas while the key stays
// in the RAM of the replica that received lease.put. Without it (single SQLite
// hub, tests) leases are purely in memory.
type LeaseRegistry interface {
	PutLeaseMeta(ctx context.Context, userID, connectorID string, exp time.Time, source string) error
	// GetLeaseMeta reports found=false when there is no row; an expired row is
	// returned as found (the caller compares exp with its clock).
	GetLeaseMeta(ctx context.Context, userID, connectorID string) (exp time.Time, source string, found bool, err error)
	DropLeaseMeta(ctx context.Context, userID, connectorID string) error
	// CountLeaseMeta counts leases not yet expired at now.
	CountLeaseMeta(ctx context.Context, now time.Time) (int, error)
}

// Options configures a Server.
type Options struct {
	Master    Master
	DB        DB
	Now       func() time.Time
	Isolation string // "uid_split" | "same_uid" | "in_process"
	Version   string
}

// Server is the keyd request engine. Transports (unix socket, tcp, in-process
// LocalCaller) feed it Requests.
type Server struct {
	db      DB
	aud     *auditor
	lim     *limiter
	now     func() time.Time
	kek     []byte
	m1      []byte
	mode    string
	iso     string
	version string
	started time.Time

	cust connectors.Custodian

	mu     sync.Mutex
	deks   map[dekKey]dekEntry
	active map[string]activeEntry
	leases map[leaseKey]*lease

	stopBG chan struct{}
	bgWG   sync.WaitGroup
}

type dekKey struct {
	user string
	ver  int
}
type dekEntry struct {
	dek []byte
	at  time.Time
}
type activeEntry struct {
	ver int
	at  time.Time
}
type leaseKey struct{ user, conn string }
type lease struct {
	dek    []byte
	exp    time.Time
	source string
}

const (
	dekCacheTTL  = 10 * time.Minute
	activeTTL    = time.Minute
	maxLeaseTTL  = 15 * time.Minute
	maxTokenTTL  = time.Hour
	maxObjectLen = 512
	maxPlaintext = 512 << 10
)

// NewServer builds a Server. The master key material is wiped from opt.Master
// once the KEK is derived.
func NewServer(o Options) (*Server, error) {
	if o.DB == nil {
		return nil, errors.New("keyd: nil db")
	}
	if len(o.Master.IKM) == 0 {
		return nil, errors.New("keyd: no key material")
	}
	kek, err := deriveKEKv2(o.Master.IKM)
	if err != nil {
		return nil, err
	}
	s := &Server{
		db: o.DB, now: o.Now, kek: kek, m1: append([]byte(nil), o.Master.M1...), mode: o.Master.Mode,
		iso: o.Isolation, version: o.Version, started: time.Now(),
		deks: map[dekKey]dekEntry{}, active: map[string]activeEntry{}, leases: map[leaseKey]*lease{},
		stopBG: make(chan struct{}),
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.iso == "" {
		s.iso = "same_uid"
	}
	o.Master.Clear()
	s.lim = newLimiter(s.now)
	s.aud = newAuditor(o.DB)
	return s, nil
}

// SetCustodian wires the connector custodian (a *connectors.Manager built with
// connectors.NewCustodian over s.Sealer()).
func (s *Server) SetCustodian(c connectors.Custodian) { s.cust = c }

// Sealer returns the sealer for the custodian Manager that runs inside keyd.
func (s *Server) Sealer() connectors.Sealer { return localSealer{s} }

// Flush waits until every queued audit row is written (tests, shutdown).
func (s *Server) Flush() { s.aud.flush() }

// Close stops background work, flushes the audit queue and wipes keys.
func (s *Server) Close() {
	select {
	case <-s.stopBG:
	default:
		close(s.stopBG)
	}
	s.bgWG.Wait()
	s.aud.close()
	s.mu.Lock()
	for _, e := range s.deks {
		clear(e.dek)
	}
	for _, l := range s.leases {
		clear(l.dek)
	}
	s.deks, s.leases = map[dekKey]dekEntry{}, map[leaseKey]*lease{}
	s.mu.Unlock()
	clear(s.kek)
	clear(s.m1)
}

// ---- keys ----

func (s *Server) activeDEK(ctx context.Context, userID string) (int, []byte, error) {
	now := s.now()
	s.mu.Lock()
	if a, ok := s.active[userID]; ok && now.Sub(a.at) < activeTTL {
		if e, ok := s.deks[dekKey{userID, a.ver}]; ok {
			s.mu.Unlock()
			return a.ver, e.dek, nil
		}
	}
	s.mu.Unlock()
	for i := 0; i < 3; i++ {
		ver, wrapped, err := s.db.ActiveUserDEK(ctx, userID)
		if errors.Is(err, ErrNoDEK) {
			dek := randBytes(dekLen)
			w, werr := wrapDEK(s.kek, dek, userID, 1)
			if werr != nil {
				return 0, nil, werr
			}
			ok, perr := s.db.PutUserDEK(ctx, userID, 1, w)
			if perr != nil {
				clear(dek)
				return 0, nil, perr
			}
			if !ok { // a concurrent creator won: read theirs
				clear(dek)
				continue
			}
			s.cacheDEK(userID, 1, dek, true)
			return 1, dek, nil
		}
		if err != nil {
			return 0, nil, err
		}
		dek, err := unwrapDEK(s.kek, wrapped, userID, ver)
		if err != nil {
			return 0, nil, err
		}
		s.cacheDEK(userID, ver, dek, true)
		return ver, dek, nil
	}
	return 0, nil, errors.New("keyd: could not create data key")
}

func (s *Server) cacheDEK(userID string, ver int, dek []byte, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.deks) > 4096 {
		for k, e := range s.deks {
			clear(e.dek)
			delete(s.deks, k)
		}
		s.active = map[string]activeEntry{}
	}
	s.deks[dekKey{userID, ver}] = dekEntry{dek: dek, at: s.now()}
	if active {
		s.active[userID] = activeEntry{ver: ver, at: s.now()}
	}
}

func (s *Server) dekFor(ctx context.Context, userID string, ver int) ([]byte, error) {
	s.mu.Lock()
	if e, ok := s.deks[dekKey{userID, ver}]; ok && s.now().Sub(e.at) < dekCacheTTL {
		s.mu.Unlock()
		return e.dek, nil
	}
	s.mu.Unlock()
	wrapped, err := s.db.UserDEK(ctx, userID, ver)
	if err != nil {
		return nil, err
	}
	dek, err := unwrapDEK(s.kek, wrapped, userID, ver)
	if err != nil {
		return nil, err
	}
	s.cacheDEK(userID, ver, dek, false)
	return dek, nil
}

// registry returns the shared lease registry when the DB provides one.
func (s *Server) registry() LeaseRegistry {
	r, _ := s.db.(LeaseRegistry)
	return r
}

// leaseDEK returns the in-RAM key of an active lease. With a shared registry
// the registry decides whether the lease still exists (so a drop or expiry on
// another replica takes effect here); the key itself is only ever present on
// the replica that received lease.put.
func (s *Server) leaseDEK(ctx context.Context, userID, conn string) ([]byte, bool) {
	k := leaseKey{userID, conn}
	s.mu.Lock()
	l := s.leases[k]
	if l == nil {
		s.mu.Unlock()
		return nil, false
	}
	if !s.now().Before(l.exp) {
		clear(l.dek)
		delete(s.leases, k)
		s.mu.Unlock()
		return nil, false
	}
	s.mu.Unlock()
	if reg := s.registry(); reg != nil {
		exp, _, found, err := reg.GetLeaseMeta(ctx, userID, conn)
		if err == nil && (!found || !s.now().Before(exp)) {
			s.dropLocal(userID, conn)
			return nil, false
		}
		if err != nil { // fail closed: cannot confirm the lease is still valid
			return nil, false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		l = s.leases[k]
		if l == nil {
			return nil, false
		}
		l.exp = exp
		return l.dek, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l = s.leases[k]
	if l == nil {
		return nil, false
	}
	return l.dek, true
}

// leaseInfo reports whether a lease is active anywhere (any replica) and when
// it ends. active without a local key means another replica holds the key.
func (s *Server) leaseInfo(ctx context.Context, userID, conn string) (active bool, exp time.Time, source string) {
	if reg := s.registry(); reg != nil {
		e, src, found, err := reg.GetLeaseMeta(ctx, userID, conn)
		if err != nil || !found || !s.now().Before(e) {
			if err == nil {
				s.dropLocal(userID, conn)
			}
			return false, time.Time{}, ""
		}
		return true, e, src
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.leases[leaseKey{userID, conn}]
	if l == nil || !s.now().Before(l.exp) {
		return false, time.Time{}, ""
	}
	return true, l.exp, l.source
}

// ---- sealing (internal, no purpose gate: used by the custodian Manager and by
// the op handlers after their own checks) ----

func (s *Server) wrapBlob(ctx context.Context, userID, purpose, objectID string, pt, prev []byte) ([]byte, error) {
	if purpose == PurposeConnector && IsZK(prev) {
		dek, ok := s.leaseDEK(ctx, userID, objectID)
		if !ok {
			return nil, ErrLeaseMissing
		}
		return sealZK(dek, userID, objectID, pt)
	}
	ver, dek, err := s.activeDEK(ctx, userID)
	if err != nil {
		return nil, err
	}
	return sealV2(dek, ver, purpose, userID, objectID, pt)
}

// unwrapBlob opens a blob of any version. upgrade is a v2 re-encryption under
// the active DEK when blob is v1 or sealed under an older DEK version.
func (s *Server) unwrapBlob(ctx context.Context, userID, purpose, objectID string, blob []byte) (pt, upgrade []byte, err error) {
	if len(blob) == 0 {
		return nil, nil, errBadBlob
	}
	switch blob[0] {
	case BlobV1:
		pt, err = openV1(s.m1, purpose, userID, objectID, blob)
		if err != nil {
			return nil, nil, err
		}
		if up, uerr := s.wrapBlob(ctx, userID, purpose, objectID, pt, nil); uerr == nil {
			upgrade = up
		}
		return pt, upgrade, nil
	case BlobV2:
		ver, verr := v2Version(blob)
		if verr != nil {
			return nil, nil, verr
		}
		dek, derr := s.dekFor(ctx, userID, ver)
		if derr != nil {
			if errors.Is(derr, ErrNoDEK) || errors.Is(derr, errBadBlob) {
				return nil, nil, errBadBlob
			}
			return nil, nil, derr
		}
		pt, err = openV2(dek, purpose, userID, objectID, blob)
		if err != nil {
			return nil, nil, err
		}
		if av, _, aerr := s.activeDEK(ctx, userID); aerr == nil && av > ver {
			if up, uerr := s.wrapBlob(ctx, userID, purpose, objectID, pt, nil); uerr == nil {
				upgrade = up
			}
		}
		return pt, upgrade, nil
	case BlobZK:
		if purpose != PurposeConnector {
			return nil, nil, errBadBlob
		}
		dek, ok := s.leaseDEK(ctx, userID, objectID)
		if !ok {
			return nil, nil, ErrLeaseMissing
		}
		pt, err = openZK(dek, userID, objectID, blob)
		return pt, nil, err
	}
	return nil, nil, errBadBlob
}

// localSealer adapts the Server to connectors.Sealer for the custodian Manager.
type localSealer struct{ s *Server }

func (l localSealer) Wrap(ctx context.Context, userID, purpose, objectID string, pt, prev []byte) ([]byte, error) {
	return l.s.wrapBlob(ctx, userID, purpose, objectID, pt, prev)
}

func (l localSealer) Unwrap(ctx context.Context, userID, purpose, objectID string, blob []byte) ([]byte, []byte, error) {
	return l.s.unwrapBlob(ctx, userID, purpose, objectID, blob)
}

// ---- request handling ----

func ok(v any) Response {
	b, _ := json.Marshal(v)
	return Response{V: ProtocolVersion, OK: true, Result: b}
}

func fail(e *Error) Response { return Response{V: ProtocolVersion, Error: e} }

func validID(s string, allowEmpty bool) bool {
	if s == "" {
		return allowEmpty
	}
	return len(s) <= maxObjectLen && !strings.ContainsAny(s, "|\x00")
}

// Handle executes one request. It never panics on bad input.
func (s *Server) Handle(ctx context.Context, req Request) (resp Response) {
	defer func() {
		resp.V, resp.ID = ProtocolVersion, req.ID
		if r := recover(); r != nil {
			log.Printf("keyd: panic in op %s: %v", req.Op, r)
			resp = Response{V: ProtocolVersion, ID: req.ID, Error: errf(CodeInternal, "internal error")}
		}
	}()
	if req.V != ProtocolVersion {
		return fail(errf(CodeBadRequest, "unsupported protocol version"))
	}
	switch req.Op {
	case OpPing:
		return ok(PingResult{Isolation: s.iso, M1: len(s.m1) > 0, Version: s.version})
	case OpStats:
		return s.opStats(ctx)
	}
	if !validID(req.UserID, false) {
		return fail(errf(CodeBadRequest, "user_id is required"))
	}
	// Per user first (a flooding user is stopped before it consumes the global
	// budget and starves everyone else), then a higher global ceiling.
	if allowed, retry := s.lim.allow("user:"+req.UserID, perUserOpsPerSec, time.Second); !allowed {
		return fail(&Error{Code: CodeRateLimited, Message: "too many operations", RetryAfterMS: ms(retry)})
	}
	if allowed, retry := s.lim.allow("global", globalOpsPerSec, time.Second); !allowed {
		return fail(&Error{Code: CodeRateLimited, Message: "too many operations", RetryAfterMS: ms(retry)})
	}
	switch req.Op {
	case OpWrap:
		return s.opWrap(ctx, req)
	case OpUnwrap:
		return s.opUnwrap(ctx, req)
	case OpToken:
		return s.opToken(ctx, req)
	case OpRevoke:
		return s.opRevoke(ctx, req)
	case OpLeasePut, OpLeaseGet, OpLeaseDrop, OpLeaseState:
		return s.opLease(ctx, req)
	case OpZKEnable, OpZKDisable:
		return s.opZK(ctx, req)
	case OpDEKRotate:
		return s.opRotate(ctx, req)
	}
	return fail(errf(CodeBadRequest, "unknown op"))
}

func ms(d time.Duration) int {
	if d < time.Millisecond {
		return 1
	}
	return int(d / time.Millisecond)
}

func (s *Server) limit(key string, n int, per time.Duration) *Error {
	if allowed, retry := s.lim.allow(key, n, per); !allowed {
		return &Error{Code: CodeRateLimited, Message: "rate limit exceeded", RetryAfterMS: ms(retry)}
	}
	return nil
}

func decodeArgs(raw json.RawMessage, v any) *Error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return errf(CodeBadRequest, "bad args")
	}
	return nil
}

// purposes callers may wrap / unwrap (the hub cannot unwrap "connector").
var (
	wrapPurposes   = map[string]bool{PurposeConnector: true, PurposeConnectorClient: true, PurposeConnectorPending: true, PurposeHubKey: true, PurposeAccountTOTP: true}
	unwrapPurposes = map[string]bool{PurposeConnectorClient: true, PurposeConnectorPending: true, PurposeHubKey: true, PurposeAccountTOTP: true}
)

func (s *Server) cryptoErr(err error) *Error {
	switch {
	case errors.Is(err, ErrLeaseMissing):
		return errf(CodeLeaseMissing, "private connector is locked")
	case errors.Is(err, errBadBlob):
		return errf(CodeAuthFailed, "blob does not open for this user and object")
	}
	log.Printf("keyd: crypto: %v", err)
	return errf(CodeInternal, "internal error")
}

func (s *Server) opWrap(ctx context.Context, req Request) Response {
	var a WrapArgs
	if e := decodeArgs(req.Args, &a); e != nil {
		return fail(e)
	}
	if !wrapPurposes[a.Purpose] {
		return fail(errf(CodePurposeDenied, "purpose not allowed"))
	}
	if !validID(a.ObjectID, false) || len(a.Plaintext) == 0 || len(a.Plaintext) > maxPlaintext {
		return fail(errf(CodeBadRequest, "bad object_id or plaintext"))
	}
	if e := s.limit("wrap:"+req.UserID, 120, time.Minute); e != nil {
		return fail(e)
	}
	pt := a.Plaintext
	if a.Purpose == PurposeConnector && len(a.Prev) > 0 {
		merged, err := s.inheritRefresh(ctx, req.UserID, a.ObjectID, pt, a.Prev)
		if err != nil {
			return fail(s.cryptoErr(err))
		}
		pt = merged
	}
	blob, err := s.wrapBlob(ctx, req.UserID, a.Purpose, a.ObjectID, pt, a.Prev)
	if err != nil {
		return fail(s.cryptoErr(err))
	}
	return ok(WrapResult{Blob: blob})
}

// inheritRefresh carries the previous bundle's refresh token ("rt") over when
// the new bundle has none (Google only returns one on first consent).
func (s *Server) inheritRefresh(ctx context.Context, userID, id string, pt, prev []byte) ([]byte, error) {
	var nb map[string]json.RawMessage
	if json.Unmarshal(pt, &nb) != nil {
		return pt, nil
	}
	if rt, has := nb["rt"]; has && string(rt) != `""` && string(rt) != "null" {
		if !IsZK(prev) {
			return pt, nil
		}
	}
	old, _, err := s.unwrapBlob(ctx, userID, PurposeConnector, id, prev)
	if err != nil {
		if errors.Is(err, ErrLeaseMissing) {
			return nil, err
		}
		return pt, nil // an unreadable previous blob is simply not inherited
	}
	defer clear(old)
	var ob map[string]json.RawMessage
	if json.Unmarshal(old, &ob) != nil {
		return pt, nil
	}
	if rt, has := ob["rt"]; has && string(rt) != `""` {
		if cur, hv := nb["rt"]; !hv || string(cur) == `""` || string(cur) == "null" {
			nb["rt"] = rt
		}
	}
	out, err := json.Marshal(nb)
	if err != nil {
		return pt, nil
	}
	return out, nil
}

func (s *Server) opUnwrap(ctx context.Context, req Request) Response {
	var a UnwrapArgs
	if e := decodeArgs(req.Args, &a); e != nil {
		return fail(e)
	}
	if !unwrapPurposes[a.Purpose] {
		return fail(errf(CodePurposeDenied, "purpose not allowed"))
	}
	if !validID(a.ObjectID, false) || len(a.Blob) == 0 {
		return fail(errf(CodeBadRequest, "bad object_id or blob"))
	}
	if a.Purpose == PurposeHubKey {
		if e := s.limit("unwrap-hubkey:"+req.UserID, 60, time.Minute); e != nil {
			s.audit(UseLogEntry{UserID: req.UserID, ConnectorID: a.ObjectID, Purpose: LogHubKeyUnwrap, Code: e.Code})
			return fail(e)
		}
	}
	pt, up, err := s.unwrapBlob(ctx, req.UserID, a.Purpose, a.ObjectID, a.Blob)
	if a.Purpose == PurposeHubKey {
		e := UseLogEntry{UserID: req.UserID, ConnectorID: a.ObjectID, Purpose: LogHubKeyUnwrap, OK: err == nil}
		if err != nil {
			e.Code = s.cryptoErr(err).Code
		}
		s.audit(e)
	}
	if err != nil {
		return fail(s.cryptoErr(err))
	}
	res := UnwrapResult{Plaintext: pt}
	if up != nil {
		res.Upgrade = &UpgradeResult{Blob: up}
	}
	return ok(res)
}

func (s *Server) audit(e UseLogEntry) {
	if e.At.IsZero() {
		e.At = s.now().UTC()
	}
	s.aud.add(e)
}

var tokenPurposes = map[string]bool{UseMCPCall: true, UseOAuthRefresh: true, UseConnectorTest: true}

func (s *Server) opToken(ctx context.Context, req Request) Response {
	var a TokenArgs
	if e := decodeArgs(req.Args, &a); e != nil {
		return fail(e)
	}
	entry := UseLogEntry{UserID: req.UserID, ConnectorID: a.ConnectorID, NodeID: a.NodeID, Tool: clip(a.Tool, 128), Purpose: a.Purpose, TaskID: clip(a.TaskID, 128)}
	deny := func(e *Error) Response {
		entry.Code = e.Code
		if !tokenPurposes[a.Purpose] {
			entry.Purpose = "invalid"
		}
		if validID(a.ConnectorID, false) {
			s.audit(entry)
		}
		return fail(e)
	}
	if !validID(a.ConnectorID, false) || !validID(a.NodeID, true) || a.Tool == "" || len(a.Tool) > 128 || !tokenPurposes[a.Purpose] {
		return deny(errf(CodePurposeDenied, "token request does not satisfy purpose binding"))
	}
	if s.cust == nil {
		return deny(errf(CodeUnavailable, "connector custody is not running"))
	}
	if _, err := s.db.GetConnector(ctx, req.UserID, a.ConnectorID); err != nil {
		if errors.Is(err, connectors.ErrNotFound) {
			return deny(errf(CodeNotFound, "no such connector"))
		}
		log.Printf("keyd: token: %v", err)
		return deny(errf(CodeInternal, "internal error"))
	}
	if a.NodeID != "" {
		owned, err := s.db.NodeOwned(ctx, req.UserID, a.NodeID)
		if err != nil {
			log.Printf("keyd: token: node check: %v", err)
			return deny(errf(CodeInternal, "internal error"))
		}
		if !owned {
			return deny(errf(CodePurposeDenied, "node does not belong to the user"))
		}
	}
	if e := s.limit("tok:"+req.UserID+"|"+a.ConnectorID, 120, time.Minute); e != nil {
		return deny(e)
	}
	if e := s.limit("tokuser:"+req.UserID, 600, time.Minute); e != nil {
		return deny(e)
	}
	secret, exp, err := s.cust.MintToken(ctx, req.UserID, a.ConnectorID)
	if err != nil {
		e := s.custErr(err)
		return deny(e)
	}
	now := s.now()
	if exp.IsZero() || exp.After(now.Add(maxTokenTTL)) {
		exp = now.Add(maxTokenTTL)
	}
	entry.OK = true
	s.audit(entry)
	return ok(TokenResult{AccessToken: secret, ExpiresAt: exp.Unix(), TokenType: "Bearer"})
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// custErr maps connector custodian errors to protocol errors.
func (s *Server) custErr(err error) *Error {
	switch {
	case errors.Is(err, ErrLeaseMissing):
		return errf(CodeLeaseMissing, "private connector is locked")
	case errors.Is(err, connectors.ErrExpired):
		e := errf(CodeProvider, "connection expired, reconnect it")
		e.Detail = "expired"
		return e
	case errors.Is(err, connectors.ErrNotFound):
		return errf(CodeNotFound, "no such connector")
	case errors.Is(err, connectors.ErrWrongType):
		e := errf(CodeBadRequest, "wrong connector type")
		e.Detail = "wrong_type"
		return e
	case errors.Is(err, connectors.ErrDisabled):
		e := errf(CodeProvider, "provider is not enabled on this hub")
		e.Detail = "disabled"
		return e
	case errors.Is(err, connectors.ErrBadBlob), errors.Is(err, errBadBlob):
		return errf(CodeAuthFailed, "connector secret does not open")
	}
	msg := err.Error()
	log.Printf("keyd: provider: %s", clip(msg, 300))
	return errf(CodeProvider, "%s", clip(msg, 200))
}

func (s *Server) opRevoke(ctx context.Context, req Request) Response {
	var a ConnectorArgs
	if e := decodeArgs(req.Args, &a); e != nil || !validID(a.ConnectorID, false) {
		return fail(errf(CodeBadRequest, "connector_id is required"))
	}
	if s.cust == nil {
		return fail(errf(CodeUnavailable, "connector custody is not running"))
	}
	entry := UseLogEntry{UserID: req.UserID, ConnectorID: a.ConnectorID, Tool: "disconnect", Purpose: LogRevoke}
	if _, err := s.db.GetConnector(ctx, req.UserID, a.ConnectorID); err != nil {
		return fail(errf(CodeNotFound, "no such connector"))
	}
	err := s.cust.RevokeAtProvider(ctx, req.UserID, a.ConnectorID)
	entry.OK = err == nil
	var res Response
	if err != nil {
		e := s.custErr(err)
		entry.Code = e.Code
		res = fail(e)
	} else {
		res = ok(struct{}{})
	}
	s.audit(entry)
	return res
}

func (s *Server) opLease(ctx context.Context, req Request) Response {
	switch req.Op {
	case OpLeasePut:
		var a LeasePutArgs
		if e := decodeArgs(req.Args, &a); e != nil {
			return fail(e)
		}
		entry := UseLogEntry{UserID: req.UserID, ConnectorID: a.ConnectorID, Tool: clip(a.Source, 64), Purpose: LogLeasePut}
		if !validID(a.ConnectorID, false) || len(a.DEK) != dekLen {
			return fail(errf(CodeBadRequest, "connector_id and a 32 byte dek are required"))
		}
		if e := s.limit("lease.put:"+req.UserID+"|"+a.ConnectorID, 10, time.Minute); e != nil {
			entry.Code = e.Code
			s.audit(entry)
			return fail(e)
		}
		rec, err := s.db.GetConnector(ctx, req.UserID, a.ConnectorID)
		if err != nil {
			return fail(errf(CodeNotFound, "no such connector"))
		}
		if !IsZK(rec.Blob) {
			return fail(errf(CodeBadRequest, "connector is not in private mode"))
		}
		if _, err := openZK(a.DEK, req.UserID, a.ConnectorID, rec.Blob); err != nil {
			entry.Code = CodeAuthFailed
			s.audit(entry)
			return fail(errf(CodeAuthFailed, "wrong key"))
		}
		ttl := time.Duration(a.TTLs) * time.Second
		if ttl <= 0 || ttl > maxLeaseTTL {
			ttl = maxLeaseTTL
		}
		exp := s.now().Add(ttl)
		if err := s.putLease(ctx, req.UserID, a.ConnectorID, a.DEK, exp, clip(a.Source, 64)); err != nil {
			return fail(errf(CodeUnavailable, "lease registry unavailable"))
		}
		entry.OK = true
		s.audit(entry)
		return ok(LeaseResult{ExpiresAt: exp.Unix(), Active: true})
	case OpLeaseGet:
		var a struct {
			ConnectorID string `json:"connector_id"`
			Purpose     string `json:"purpose"`
		}
		if e := decodeArgs(req.Args, &a); e != nil || !validID(a.ConnectorID, false) {
			return fail(errf(CodeBadRequest, "connector_id is required"))
		}
		entry := UseLogEntry{UserID: req.UserID, ConnectorID: a.ConnectorID, Purpose: LogLeaseGet}
		if a.Purpose != PurposeConnectorZK {
			entry.Code = CodePurposeDenied
			s.audit(entry)
			return fail(errf(CodePurposeDenied, "lease.get requires purpose connector_zk"))
		}
		dek, okk := s.leaseDEK(ctx, req.UserID, a.ConnectorID)
		if !okk {
			entry.Code = CodeLeaseMissing
			s.audit(entry)
			if act, _, _ := s.leaseInfo(ctx, req.UserID, a.ConnectorID); act {
				return fail(errf(CodeLeaseMissing, "lease is active on another replica; unlock again"))
			}
			return fail(errf(CodeLeaseMissing, "no active lease"))
		}
		entry.OK = true
		s.audit(entry)
		_, exp, src := s.leaseInfo(ctx, req.UserID, a.ConnectorID)
		return ok(LeaseResult{DEK: append([]byte(nil), dek...), ExpiresAt: exp.Unix(), Active: true, Source: src})
	case OpLeaseDrop:
		var a ConnectorArgs
		if e := decodeArgs(req.Args, &a); e != nil || !validID(a.ConnectorID, false) {
			return fail(errf(CodeBadRequest, "connector_id is required"))
		}
		s.dropLease(ctx, req.UserID, a.ConnectorID)
		s.audit(UseLogEntry{UserID: req.UserID, ConnectorID: a.ConnectorID, Purpose: LogLeaseDrop, OK: true})
		return ok(struct{}{})
	default: // lease.status
		var a ConnectorArgs
		if e := decodeArgs(req.Args, &a); e != nil || !validID(a.ConnectorID, false) {
			return fail(errf(CodeBadRequest, "connector_id is required"))
		}
		act, exp, src := s.leaseInfo(ctx, req.UserID, a.ConnectorID)
		if !act {
			return ok(LeaseResult{})
		}
		return ok(LeaseResult{Active: true, ExpiresAt: exp.Unix(), Source: src})
	}
}

// putLease keeps the key in RAM and records only metadata (expiry, source) in
// the shared registry. Key material never reaches the registry.
func (s *Server) putLease(ctx context.Context, user, conn string, dek []byte, exp time.Time, source string) error {
	if reg := s.registry(); reg != nil {
		if err := reg.PutLeaseMeta(ctx, user, conn, exp, source); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := leaseKey{user, conn}
	if old := s.leases[k]; old != nil {
		clear(old.dek)
	}
	s.leases[k] = &lease{dek: append([]byte(nil), dek...), exp: exp, source: source}
	return nil
}

func (s *Server) dropLocal(user, conn string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := leaseKey{user, conn}
	if l := s.leases[k]; l != nil {
		clear(l.dek)
		delete(s.leases, k)
	}
}

// dropLease forgets the lease on every replica (registry row) and here.
func (s *Server) dropLease(ctx context.Context, user, conn string) {
	if reg := s.registry(); reg != nil {
		_ = reg.DropLeaseMeta(ctx, user, conn)
	}
	s.dropLocal(user, conn)
}

// opZK switches a connector into / out of private (zero-knowledge) mode. The
// supplied key is only ever held in RAM (lease) by keyd.
func (s *Server) opZK(ctx context.Context, req Request) Response {
	var a ZKArgs
	if e := decodeArgs(req.Args, &a); e != nil || !validID(a.ConnectorID, false) {
		return fail(errf(CodeBadRequest, "connector_id is required"))
	}
	if s.cust == nil {
		return fail(errf(CodeUnavailable, "connector custody is not running"))
	}
	entry := UseLogEntry{UserID: req.UserID, ConnectorID: a.ConnectorID, Purpose: LogZKEnable, Tool: "private_mode"}
	user, id := req.UserID, a.ConnectorID
	var err error
	if req.Op == OpZKEnable {
		if len(a.DEK) != dekLen {
			return fail(errf(CodeBadRequest, "a 32 byte dek is required"))
		}
		err = s.cust.ReplaceBlob(ctx, user, id, func(rec connectors.Record) ([]byte, error) {
			if IsZK(rec.Blob) {
				return nil, errAlreadyPrivate
			}
			pt, _, uerr := s.unwrapBlob(ctx, user, PurposeConnector, id, rec.Blob)
			if uerr != nil {
				return nil, uerr
			}
			defer clear(pt)
			return sealZK(a.DEK, user, id, pt)
		})
		if err == nil {
			ttl := time.Duration(a.TTLs) * time.Second
			if ttl <= 0 || ttl > maxLeaseTTL {
				ttl = maxLeaseTTL
			}
			exp := s.now().Add(ttl)
			if perr := s.putLease(ctx, user, id, a.DEK, exp, "browser"); perr != nil {
				return fail(errf(CodeUnavailable, "lease registry unavailable"))
			}
			entry.OK = true
			s.audit(entry)
			return ok(LeaseResult{Active: true, ExpiresAt: exp.Unix()})
		}
	} else {
		entry.Purpose = LogZKDisable
		err = s.cust.ReplaceBlob(ctx, user, id, func(rec connectors.Record) ([]byte, error) {
			if !IsZK(rec.Blob) {
				return nil, errNotPrivate
			}
			pt, _, uerr := s.unwrapBlob(ctx, user, PurposeConnector, id, rec.Blob)
			if uerr != nil {
				return nil, uerr
			}
			defer clear(pt)
			return s.wrapBlob(ctx, user, PurposeConnector, id, pt, nil)
		})
		if err == nil {
			s.dropLease(ctx, user, id)
			entry.OK = true
			s.audit(entry)
			return ok(struct{}{})
		}
	}
	var e *Error
	switch {
	case errors.Is(err, errAlreadyPrivate), errors.Is(err, errNotPrivate):
		e = errf(CodeBadRequest, "%s", err.Error())
	case errors.Is(err, connectors.ErrNotFound):
		e = errf(CodeNotFound, "no such connector, or it changed meanwhile; try again")
	default:
		e = s.cryptoErr(err)
	}
	entry.Code = e.Code
	s.audit(entry)
	return fail(e)
}

func (s *Server) opRotate(ctx context.Context, req Request) Response {
	entry := UseLogEntry{UserID: req.UserID, Purpose: LogDEKRotate}
	ver, _, err := s.activeDEK(ctx, req.UserID)
	if err != nil {
		e := s.cryptoErr(err)
		entry.Code = e.Code
		s.audit(entry)
		return fail(e)
	}
	next := ver + 1
	dek := randBytes(dekLen)
	w, err := wrapDEK(s.kek, dek, req.UserID, next)
	if err != nil {
		clear(dek)
		return fail(s.cryptoErr(err))
	}
	inserted, err := s.db.PutUserDEK(ctx, req.UserID, next, w)
	if err != nil {
		clear(dek)
		e := s.cryptoErr(err)
		entry.Code = e.Code
		s.audit(entry)
		return fail(e)
	}
	if !inserted { // somebody rotated concurrently: report what is active now
		clear(dek)
		s.mu.Lock()
		delete(s.active, req.UserID)
		s.mu.Unlock()
		nv, _, _ := s.activeDEK(ctx, req.UserID)
		entry.OK = true
		s.audit(entry)
		return ok(RotateResult{DEKVer: nv})
	}
	s.cacheDEK(req.UserID, next, dek, true)
	entry.OK = true
	s.audit(entry)
	// Old blobs stay readable (old versions are kept) and are re-encrypted
	// lazily when read (unwrapBlob returns an upgrade) and by the background pass.
	return ok(RotateResult{DEKVer: next})
}

func (s *Server) opStats(ctx context.Context) Response {
	st := Stats{Isolation: s.iso, UptimeS: int64(time.Since(s.started).Seconds()), AuditDrops: s.aud.drops.Load(), KEKMode: s.mode}
	st.V1Remaining, _ = s.db.CountV1Blobs(ctx)
	st.DEKs, _ = s.db.CountUserDEKs(ctx)
	if reg := s.registry(); reg != nil {
		if n, err := reg.CountLeaseMeta(ctx, s.now()); err == nil {
			st.Leases = n
			return ok(st)
		}
	}
	s.mu.Lock()
	for k, l := range s.leases {
		if s.now().Before(l.exp) {
			st.Leases++
		} else {
			clear(l.dek)
			delete(s.leases, k)
		}
	}
	s.mu.Unlock()
	return ok(st)
}

// StartBackground runs the lazy v1 -> v2 upgrade pass for connectors (about 20
// rows/s) and the daily use-log retention sweep (90 days).
func (s *Server) StartBackground(ctx context.Context) {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		upg := time.NewTicker(time.Minute)
		prune := time.NewTicker(24 * time.Hour)
		defer upg.Stop()
		defer prune.Stop()
		s.upgradePass(ctx)
		s.pruneLog(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopBG:
				return
			case <-upg.C:
				s.upgradePass(ctx)
			case <-prune.C:
				s.pruneLog(ctx)
			}
		}
	}()
}

func (s *Server) pruneLog(ctx context.Context) {
	if n, err := s.db.PruneUseLog(ctx, s.now().Add(-90*24*time.Hour)); err != nil {
		log.Printf("keyd: prune use log: %v", err)
	} else if n > 0 {
		log.Printf("keyd: pruned %d old use-log rows", n)
	}
}

func (s *Server) upgradePass(ctx context.Context) {
	if s.cust == nil || len(s.m1) == 0 {
		return
	}
	refs, err := s.db.ListV1Connectors(ctx, 200)
	if err != nil || len(refs) == 0 {
		return
	}
	t := time.NewTicker(50 * time.Millisecond) // 20 rows/s
	defer t.Stop()
	for _, r := range refs {
		select {
		case <-ctx.Done():
			return
		case <-s.stopBG:
			return
		case <-t.C:
		}
		if err := s.cust.Touch(ctx, r.UserID, r.ID); err != nil {
			log.Printf("keyd: background upgrade of a connector failed")
		}
	}
}

// ---- in-process caller ----

// Caller sends one op and decodes the result. Implemented by Client (socket)
// and LocalCaller (in-process, tests).
type Caller interface {
	Call(ctx context.Context, op, userID string, args, result any) error
}

// LocalCaller calls a Server directly.
type LocalCaller struct{ S *Server }

// Call implements Caller.
func (l LocalCaller) Call(ctx context.Context, op, userID string, args, result any) error {
	var raw json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		raw = b
	}
	resp := l.S.Handle(ctx, Request{V: ProtocolVersion, ID: "local", Op: op, UserID: userID, Args: raw})
	return decodeResponse(resp, result)
}

func decodeResponse(resp Response, result any) error {
	if !resp.OK {
		if resp.Error == nil {
			return errf(CodeInternal, "empty error")
		}
		return resp.Error
	}
	if result != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return fmt.Errorf("keyd: bad result: %w", err)
		}
	}
	return nil
}
