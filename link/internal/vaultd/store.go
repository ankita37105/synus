package vaultd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/seal"
)

// Limits (PVAULT-NODE 4).
const (
	maxItems       = 500
	maxRecordBytes = 256 << 10
	maxSessionRec  = 1 << 20
	pendingMaxAge  = 30 * 24 * time.Hour  // swept after this only when a synced copy exists
	pendingHardAge = 365 * 24 * time.Hour // never kept longer than this
	// A record that came from another server (Source "peer") is not kept past this even without a synced copy:
	// the origin server still holds its own copy for the full pendingHardAge.
	pendingPeerMaxAge = 90 * 24 * time.Hour
)

// Store is the on-disk state of the daemon.
type Store struct {
	mu   sync.Mutex // serialises mutations and multi-file reads (held by the ops layer)
	dir  string
	key  []byte // node data key (vault.key)
	kp   *seal.Keypair
	Now  func() time.Time
	dead bool // set by Wipe
}

// Trust is trust.json: the pinned signing key, user and last accepted roster.
type Trust struct {
	V         int    `json:"v"`
	UserID    string `json:"user_id"`
	SignPub   string `json:"sign_pub"`
	Roster    string `json:"roster"`
	RosterSig string `json:"roster_sig"`
	RosterTS  int64  `json:"roster_ts"`
	// Unconfirmed: the signing key was accepted on first use but nobody has compared its fingerprint locally
	// yet (synus-vaultd trust-confirm). Grants, session sync and recovery are refused until then. Absent on
	// pre-existing installs, which stay trusted.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// SignedGrants: this node has accepted a browser-signed grant; from then on unsigned pv.put is refused.
	SignedGrants bool `json:"signed_grants,omitempty"`
}

// itemRec is the plaintext of items/<id>.rec.
type itemRec struct {
	Type      string   `json:"type"`
	Version   int64    `json:"version"`
	CT        string   `json:"ct"`
	IK        string   `json:"ik"`
	BlindSite string   `json:"blind_site,omitempty"`
	Sites     []string `json:"sites,omitempty"`
}

// pendingRec is the plaintext of pending/<id>.rec.
type pendingRec struct {
	Origin    string `json:"origin"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	Label     string `json:"label"`
	CreatedAt int64  `json:"created_at"`
	Inboxed   bool   `json:"inboxed,omitempty"`
	Legacy    bool   `json:"legacy,omitempty"`
	Extra     string `json:"extra,omitempty"`
	SiteURL   string `json:"site_url,omitempty"`
	SignupID  string `json:"signup_id,omitempty"`
	// SignupRev orders the versions of one signup for the browser and the peer copies: 1 on creation, +1 on every
	// replace. Only set on records that have a SignupID.
	SignupRev int64  `json:"signup_rev,omitempty"`
	Notes     string `json:"notes,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
	// PeerNodes lists the roster nodes the last pv.peer was queued for. Informational only: the hub does not
	// acknowledge a stored delivery, so it is NOT used to skip a node (every roster arrival resends).
	PeerNodes []string `json:"peer_nodes,omitempty"`
	// Source "peer": the record came from another server of the same user (pv.peer), SourceNode is its roster id
	// and PeerTS the sender's timestamp of that version (older deliveries never overwrite a newer one).
	Source     string `json:"source,omitempty"`
	SourceNode string `json:"source_node,omitempty"`
	PeerTS     int64  `json:"peer_ts,omitempty"`
}

// sessionRec is the plaintext of sessions/<site>.rec.
type sessionRec struct {
	Origin       string          `json:"origin"`
	StorageState json.RawMessage `json:"storage_state"`
	CapturedAt   int64           `json:"captured_at"`
	FromNode     string          `json:"from_node,omitempty"`
	ItemID       string          `json:"item_id,omitempty"` // the login item this session belongs to ("" = legacy per-site)
}

// OpenStore opens (creating on first use) the store at dir. In production dir is
// /var/lib/synus-vault, 0700 and owned by the daemon user; anything else is refused.
func OpenStore(dir string) (*Store, error) {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create store: %w", err)
		}
	}
	if err := checkRootDir(dir); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, Now: time.Now}
	var err error
	if s.key, err = loadDataKey(dir); err != nil {
		return nil, err
	}
	if err := s.loadIdentity(); err != nil {
		return nil, err
	}
	for _, d := range []string{"items", "pending", "sessions", "outbox"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// loadDataKey prefers a systemd credential, else creates/reads <dir>/vault.key.
func loadDataKey(dir string) ([]byte, error) {
	if cd := os.Getenv("CREDENTIALS_DIRECTORY"); cd != "" {
		if b, err := os.ReadFile(filepath.Join(cd, "vault.key")); err == nil {
			if len(b) != 32 {
				return nil, errors.New("credential vault.key must be 32 bytes")
			}
			return b, nil
		}
	}
	path := filepath.Join(dir, "vault.key")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		k := randBytes(32)
		_, werr := f.Write(k)
		if cerr := f.Sync(); werr == nil {
			werr = cerr
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(path)
			return nil, werr
		}
		return k, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err := checkKeyFile(path); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) != 32 {
		return nil, errors.New("vault.key is corrupt")
	}
	return b, nil
}

type identityFile struct {
	V   int    `json:"v"`
	Sk  string `json:"x25519_sk"`
	Pub string `json:"x25519_pk"`
}

func (s *Store) loadIdentity() error {
	path := filepath.Join(s.dir, "identity.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		kp, err := seal.Generate()
		if err != nil {
			return err
		}
		pt, _ := json.Marshal(identityFile{V: 1, Sk: enc(kp.Private[:]), Pub: enc(kp.Public[:])})
		blob, err := sealBlob(s.key, pt, aadNodeIdentity)
		if err != nil {
			return err
		}
		if err := fsutil.WriteFileAtomic(path, []byte(enc(blob)), 0o600); err != nil {
			return err
		}
		s.kp = kp
		return nil
	}
	if err != nil {
		return err
	}
	blob, err := dec(strings.TrimSpace(string(raw)))
	if err != nil {
		return errors.New("identity.json is corrupt")
	}
	pt, err := openBlob(s.key, blob, aadNodeIdentity)
	if err != nil {
		return errors.New("identity.json could not be opened (wrong vault.key?)")
	}
	defer zero(pt)
	var idf identityFile
	if err := json.Unmarshal(pt, &idf); err != nil || idf.V != 1 {
		return errors.New("identity.json is corrupt")
	}
	sk, err1 := dec(idf.Sk)
	pk, err2 := dec(idf.Pub)
	if err1 != nil || err2 != nil || len(sk) != 32 || len(pk) != 32 {
		return errors.New("identity.json is corrupt")
	}
	s.kp = &seal.Keypair{}
	copy(s.kp.Private[:], sk)
	copy(s.kp.Public[:], pk)
	return nil
}

// Keypair is the vault X25519 key (never the synus-link key).
func (s *Store) Keypair() *seal.Keypair { return s.kp }

// Dir returns the store root.
func (s *Store) Dir() string { return s.dir }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// ---- generic .rec files ----

type recHeader struct {
	U string `json:"u"`
	N int64  `json:"n"`
}

// writeRec stores plaintext as "<json header>\n<b64 blob>". The header carries the user and
// version that the AAD needs before the blob can be opened; it is authenticated by the AAD.
func (s *Store) writeRec(path, user, id string, n int64, plaintext []byte) error {
	blob, err := sealBlob(s.key, plaintext, aadNode(user, id, n))
	if err != nil {
		return err
	}
	h, _ := json.Marshal(recHeader{U: user, N: n})
	data := append(append(h, '\n'), []byte(enc(blob))...)
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

// readRec returns the header and decrypted plaintext of path.
func (s *Store) readRec(path, id string) (recHeader, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return recHeader{}, nil, err
	}
	i := bytes.IndexByte(raw, '\n')
	if i < 0 {
		return recHeader{}, nil, errors.New("record is corrupt")
	}
	var h recHeader
	if err := json.Unmarshal(raw[:i], &h); err != nil {
		return h, nil, errors.New("record is corrupt")
	}
	blob, err := dec(strings.TrimSpace(string(raw[i+1:])))
	if err != nil {
		return h, nil, errors.New("record is corrupt")
	}
	pt, err := openBlob(s.key, blob, aadNode(h.U, id, h.N))
	if err != nil {
		return h, nil, errors.New("record failed authentication")
	}
	return h, pt, nil
}

// ---- trust ----

func (s *Store) trustPath() string { return filepath.Join(s.dir, "trust.json") }

// LoadTrust returns the pinned trust state or nil when no roster was accepted yet.
func (s *Store) LoadTrust() (*Trust, error) {
	raw, err := os.ReadFile(s.trustPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t Trust
	if err := json.Unmarshal(raw, &t); err != nil || t.V != 1 {
		return nil, errors.New("trust.json is corrupt")
	}
	return &t, nil
}

func (s *Store) saveTrust(t *Trust) error {
	t.V = 1
	b, _ := json.Marshal(t)
	return fsutil.WriteFileAtomic(s.trustPath(), b, 0o600)
}

// ---- items ----

func (s *Store) itemPath(id string) string { return filepath.Join(s.dir, "items", id+".rec") }

func (s *Store) loadItem(user, id string) (*itemRec, error) {
	h, pt, err := s.readRec(s.itemPath(id), id)
	if err != nil {
		return nil, err
	}
	defer zero(pt)
	if h.U != user {
		return nil, errors.New("record belongs to another user")
	}
	var r itemRec
	if err := json.Unmarshal(pt, &r); err != nil || r.Version != h.N {
		return nil, errors.New("record is corrupt")
	}
	return &r, nil
}

func (s *Store) saveItem(user, id string, r *itemRec) error {
	pt, err := json.Marshal(r)
	if err != nil {
		return err
	}
	defer zero(pt)
	if (len(pt) > maxRecordBytes && r.Type != "session") || len(pt) > maxSessionRec {
		return errf("too_large", "record is too large")
	}
	return s.writeRec(s.itemPath(id), user, id, r.Version, pt)
}

func (s *Store) itemIDs() ([]string, error) {
	return recIDs(filepath.Join(s.dir, "items"))
}

func recIDs(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range es {
		if n := e.Name(); strings.HasSuffix(n, ".rec") && !e.IsDir() {
			ids = append(ids, strings.TrimSuffix(n, ".rec"))
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// itemHeader reads only the cleartext header (user, version) of an item file.
func (s *Store) itemHeader(id string) (recHeader, error) {
	raw, err := os.ReadFile(s.itemPath(id))
	if err != nil {
		return recHeader{}, err
	}
	i := bytes.IndexByte(raw, '\n')
	if i < 0 {
		return recHeader{}, errors.New("record is corrupt")
	}
	var h recHeader
	if err := json.Unmarshal(raw[:i], &h); err != nil {
		return recHeader{}, errors.New("record is corrupt")
	}
	return h, nil
}

func (s *Store) deleteItem(id string) error { return shred(s.itemPath(id)) }

// shred overwrites a file with zeros then unlinks it (O_NOFOLLOW, fstat on the opened
// descriptor, unlinkat on the parent directory). A missing file is not an error.
func shred(path string) error { return secureShred(path, false) }

// ---- pending (save_login before the user imports it) ----

func (s *Store) pendingPath(id string) string { return filepath.Join(s.dir, "pending", id+".rec") }

func (s *Store) savePending(id string, p *pendingRec) error {
	pt, _ := json.Marshal(p)
	defer zero(pt)
	return s.writeRec(s.pendingPath(id), "pending", id, 0, pt)
}

func (s *Store) loadPending(id string) (*pendingRec, error) {
	_, pt, err := s.readRec(s.pendingPath(id), id)
	if err != nil {
		return nil, err
	}
	defer zero(pt)
	var p pendingRec
	if err := json.Unmarshal(pt, &p); err != nil {
		return nil, errors.New("record is corrupt")
	}
	return &p, nil
}

func (s *Store) pendingIDs() ([]string, error) { return recIDs(filepath.Join(s.dir, "pending")) }

// ---- sessions ----

func (s *Store) sessionPath(site string) string { return filepath.Join(s.dir, "sessions", site+".rec") }

func (s *Store) saveSession(site string, r *sessionRec) error {
	pt, _ := json.Marshal(r)
	defer zero(pt)
	if len(pt) > maxSessionRec {
		return errf("too_large", "session is too large")
	}
	return s.writeRec(s.sessionPath(site), "session", site, 0, pt)
}

func (s *Store) loadSession(site string) (*sessionRec, error) {
	_, pt, err := s.readRec(s.sessionPath(site), site)
	if err != nil {
		return nil, err
	}
	defer zero(pt)
	var r sessionRec
	if err := json.Unmarshal(pt, &r); err != nil {
		return nil, errors.New("record is corrupt")
	}
	return &r, nil
}

// sessionKey is the record key of a session: the origin hash alone (legacy, per site) or
// "<site>.<item_id>" (one record per login item, so two accounts on one site never share a session).
func sessionKey(site, itemID string) string {
	if itemID == "" {
		return site
	}
	return site + "." + itemID
}

// siteOfKey returns the origin hash part of a session key (what the hub sees as origin_blind).
func siteOfKey(key string) string {
	if len(key) > 43 {
		return key[:43]
	}
	return key
}

// itemOfKey returns the item id of a per-item session key ("" for a legacy per-site key).
func itemOfKey(key string) string {
	if len(key) > 44 && key[43] == '.' {
		return key[44:]
	}
	return ""
}

// shredSessionsOfSite deletes the legacy and every per-item session record of a site.
func (s *Store) shredSessionsOfSite(site string) {
	keys, _ := s.sessionSites()
	for _, k := range keys {
		if siteOfKey(k) == site {
			_ = shred(s.sessionPath(k))
		}
	}
	_ = shred(s.sessionPath(site))
}

func (s *Store) sessionSites() ([]string, error) { return recIDs(filepath.Join(s.dir, "sessions")) }

// ---- outbox ----

// OutFrame is a queued outbound frame (already sealed to other parties).
type OutFrame struct {
	OutboxID string          `json:"outbox_id"`
	Type     string          `json:"type"`
	Data     json.RawMessage `json:"data"`
}

func (s *Store) queueOut(typ string, data any) (string, error) {
	d, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	id := fmt.Sprintf("%020d-%s", s.now().UnixNano(), newID())
	b, _ := json.Marshal(OutFrame{OutboxID: id, Type: typ, Data: d})
	if err := fsutil.WriteFileAtomic(filepath.Join(s.dir, "outbox", id+".json"), b, 0o600); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) pullOut(max int) ([]OutFrame, error) {
	if max <= 0 || max > 200 {
		max = 50
	}
	es, err := os.ReadDir(filepath.Join(s.dir, "outbox"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".json") && !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	out := []OutFrame{}
	for _, n := range names {
		if len(out) >= max {
			break
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, "outbox", n))
		if err != nil {
			continue
		}
		var f OutFrame
		if json.Unmarshal(raw, &f) == nil && f.OutboxID != "" {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *Store) ackOut(ids []string) {
	for _, id := range ids {
		if !validID(id) {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, "outbox", id+".json"))
	}
}

// ---- recovery state ----

func (s *Store) recoveryPath() string { return filepath.Join(s.dir, "recovery.json") }

func (s *Store) loadRecovery() (*recoveryState, error) {
	raw, err := os.ReadFile(s.recoveryPath())
	if errors.Is(err, fs.ErrNotExist) {
		return &recoveryState{Requests: map[string]*recoveryReq{}}, nil
	}
	if err != nil {
		return nil, err
	}
	blob, err := dec(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, errors.New("recovery.json is corrupt")
	}
	pt, err := openBlob(s.key, blob, aadNodeRecovery)
	if err != nil {
		return nil, errors.New("recovery.json failed authentication")
	}
	defer zero(pt)
	var r recoveryState
	if err := json.Unmarshal(pt, &r); err != nil {
		return nil, errors.New("recovery.json is corrupt")
	}
	if r.Requests == nil {
		r.Requests = map[string]*recoveryReq{}
	}
	return &r, nil
}

func (s *Store) saveRecovery(r *recoveryState) error {
	pt, _ := json.Marshal(r)
	defer zero(pt)
	blob, err := sealBlob(s.key, pt, aadNodeRecovery)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.recoveryPath(), []byte(enc(blob)), 0o600)
}

// ---- audit ----

const auditMax = 5 << 20

// Audit appends one JSONL line. It never receives values: callers pass names only.
func (s *Store) Audit(op string, uid, pid int, item, label, target string, ok bool, code string) {
	if s.dead {
		return
	}
	p := filepath.Join(s.dir, "audit.log")
	if fi, err := os.Stat(p); err == nil && fi.Size() > auditMax {
		_ = os.Rename(p, p+".1")
	}
	line, _ := json.Marshal(map[string]any{"ts": s.now().Unix(), "op": op, "uid": uid, "pid": pid,
		"item_id": item, "label": label, "target": target, "ok": ok, "code": code})
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}

// Wipe overwrites and removes every record and key. The store is unusable afterwards.
func (s *Store) Wipe() error {
	var first error
	_ = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if e := shred(p); e != nil && first == nil {
			first = e
		}
		return nil
	})
	for _, d := range []string{"items", "pending", "sessions", "outbox"} {
		_ = os.Remove(filepath.Join(s.dir, d))
	}
	s.dead = true
	return first
}
