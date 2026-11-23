package vaultd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/synus/link/internal/fsutil"
)

// Peer replay memory. The hub can replay any pv.peer delivery it ever saw. Without a memory, a login that was
// delivered, then removed on this server (the user's synced copy arrived, the 90 day sweep, a manual delete)
// would come back from a replayed old delivery. So the highest delivery timestamp per
// (sender node, signup id | origin+username) is kept in peerseen.json, sealed with the data key like the other
// state files, and a delivery whose ts is not newer is acknowledged but not stored.
const (
	peerSeenKeep = 90 * 24 * time.Hour // the hub keeps a delivery 30 days; this is three times that
	peerSeenMax  = 20000               // hard cap on entries (oldest dropped first)
)

type peerSeenEntry struct {
	TS int64 `json:"ts"` // sender timestamp of the newest delivery seen
	At int64 `json:"at"` // when this node last saw one (for expiry)
}

type peerSeenState struct {
	V       int                      `json:"v"`
	Entries map[string]peerSeenEntry `json:"entries"`
}

func (s *Store) peerSeenPath() string { return filepath.Join(s.dir, "peerseen.json") }

// peerSeenKey hides the origin and username (the file is sealed anyway) and keeps signup-id and
// origin+username keys apart.
func peerSeenKey(fromNode, signupID, origin, username string) string {
	k := "o\x00" + origin + "\x00" + username
	if signupID != "" {
		k = "s\x00" + signupID
	}
	sum := sha256.Sum256([]byte(fromNode + "\x00" + k))
	return hex.EncodeToString(sum[:])
}

func (s *Store) loadPeerSeen() (*peerSeenState, error) {
	raw, err := os.ReadFile(s.peerSeenPath())
	if errors.Is(err, fs.ErrNotExist) {
		return &peerSeenState{V: 1, Entries: map[string]peerSeenEntry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	blob, err := dec(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, errors.New("peerseen.json is corrupt")
	}
	pt, err := openBlob(s.key, blob, aadNodePeerSeen)
	if err != nil {
		return nil, errors.New("peerseen.json failed authentication")
	}
	defer zero(pt)
	var st peerSeenState
	if err := json.Unmarshal(pt, &st); err != nil {
		return nil, errors.New("peerseen.json is corrupt")
	}
	if st.Entries == nil {
		st.Entries = map[string]peerSeenEntry{}
	}
	return &st, nil
}

func (s *Store) savePeerSeen(st *peerSeenState) error {
	st.V = 1
	pt, _ := json.Marshal(st)
	defer zero(pt)
	blob, err := sealBlob(s.key, pt, aadNodePeerSeen)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.peerSeenPath(), []byte(enc(blob)), 0o600)
}

// prunePeerSeen drops entries not touched for peerSeenKeep and trims to peerSeenMax.
func prunePeerSeen(st *peerSeenState, now time.Time) {
	cut := now.Add(-peerSeenKeep).Unix()
	for k, e := range st.Entries {
		if e.At < cut {
			delete(st.Entries, k)
		}
	}
	if len(st.Entries) <= peerSeenMax {
		return
	}
	type kv struct {
		k  string
		at int64
	}
	all := make([]kv, 0, len(st.Entries))
	for k, e := range st.Entries {
		all = append(all, kv{k, e.At})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at < all[j].at })
	for _, x := range all[:len(all)-peerSeenMax] {
		delete(st.Entries, x.k)
	}
}

// peerSeenRecord notes that a delivery with sender timestamp ts was handled. Caller holds S.mu.
func (d *Daemon) peerSeenRecord(key string, ts int64) error {
	st, err := d.S.loadPeerSeen()
	if err != nil {
		return err
	}
	now := d.now()
	if cur, ok := st.Entries[key]; !ok || ts > cur.TS {
		st.Entries[key] = peerSeenEntry{TS: ts, At: now.Unix()}
	} else {
		st.Entries[key] = peerSeenEntry{TS: cur.TS, At: now.Unix()}
	}
	prunePeerSeen(st, now)
	return d.S.savePeerSeen(st)
}
