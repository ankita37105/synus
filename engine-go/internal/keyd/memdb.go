package keyd

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/synus/hub/internal/connectors"
)

// MemDB is an in-memory DB for tests (also usable by other packages' tests).
// Connector rows live in the wrapped connectors.Store so a hub-side Manager and
// the custodian Manager see the same rows.
type MemDB struct {
	Conns connectors.Store

	mu     sync.Mutex
	deks   map[string]map[int][]byte
	active map[string]int
	log    []UseLogEntry
	nextID int64
	// Nodes maps node id -> owner user id.
	Nodes      map[string]string
	extraUsers []string
	// LogFail makes AddUseLog fail (tests of audit failure handling).
	LogFail bool
	leases  map[[2]string]memLease
}

// NewMemDB wraps conns (use connectors.NewMemStore()).
func NewMemDB(conns connectors.Store) *MemDB {
	return &MemDB{Conns: conns, deks: map[string]map[int][]byte{}, active: map[string]int{}, Nodes: map[string]string{}}
}

func (m *MemDB) GetConnector(ctx context.Context, userID, id string) (connectors.Record, error) {
	return m.Conns.GetConnector(ctx, userID, id)
}

func (m *MemDB) UpdateConnector(ctx context.Context, r connectors.Record, prev []byte) error {
	return m.Conns.UpdateConnector(ctx, r, prev)
}

func (m *MemDB) ActiveUserDEK(_ context.Context, userID string) (int, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.active[userID]
	if !ok {
		return 0, nil, ErrNoDEK
	}
	return v, append([]byte(nil), m.deks[userID][v]...), nil
}

func (m *MemDB) UserDEK(_ context.Context, userID string, ver int) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.deks[userID][ver]
	if !ok {
		return nil, ErrNoDEK
	}
	return append([]byte(nil), w...), nil
}

func (m *MemDB) PutUserDEK(_ context.Context, userID string, ver int, wrapped []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.deks[userID][ver]; exists {
		return false, nil
	}
	if ver == 1 {
		if _, has := m.active[userID]; has {
			return false, nil
		}
	} else if m.active[userID] != ver-1 {
		return false, nil
	}
	if m.deks[userID] == nil {
		m.deks[userID] = map[int][]byte{}
	}
	m.deks[userID][ver] = append([]byte(nil), wrapped...)
	m.active[userID] = ver
	return true, nil
}

func (m *MemDB) CountUserDEKs(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, v := range m.deks {
		n += len(v)
	}
	return n, nil
}

func (m *MemDB) CountV1Blobs(ctx context.Context) (int, error) {
	n := 0
	for _, r := range m.allConnectors(ctx) {
		if IsV1(r.Blob) {
			n++
		}
	}
	return n, nil
}

func (m *MemDB) allConnectors(ctx context.Context) []connectors.Record {
	m.mu.Lock()
	users := map[string]bool{}
	for _, u := range m.Nodes {
		users[u] = true
	}
	for _, u := range m.extraUsers {
		users[u] = true
	}
	m.mu.Unlock()
	var out []connectors.Record
	for u := range users {
		rs, _ := m.Conns.ListConnectors(ctx, u)
		out = append(out, rs...)
	}
	return out
}

// TrackUser makes CountV1Blobs/ListV1Connectors scan the user's connectors
// (MemDB has no user table).
func (m *MemDB) TrackUser(u string) {
	m.mu.Lock()
	m.extraUsers = append(m.extraUsers, u)
	m.mu.Unlock()
}

func (m *MemDB) ListV1Connectors(ctx context.Context, limit int) ([]ConnRef, error) {
	var out []ConnRef
	for _, r := range m.allConnectors(ctx) {
		if IsV1(r.Blob) && len(out) < limit {
			out = append(out, ConnRef{UserID: r.UserID, ID: r.ID})
		}
	}
	return out, nil
}

func (m *MemDB) NodeOwned(_ context.Context, userID, nodeID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Nodes[nodeID] == userID && userID != "", nil
}

func (m *MemDB) AddUseLog(_ context.Context, e UseLogEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.LogFail {
		return context.DeadlineExceeded
	}
	m.nextID++
	e.ID = m.nextID
	m.log = append(m.log, e)
	return nil
}

func (m *MemDB) ListUseLog(_ context.Context, userID, connectorID string, limit int) ([]UseLogEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []UseLogEntry
	for _, e := range m.log {
		if e.UserID == userID && (connectorID == "" || e.ConnectorID == connectorID) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemDB) PruneUseLog(_ context.Context, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keep []UseLogEntry
	var n int64
	for _, e := range m.log {
		if e.At.Before(before) {
			n++
		} else {
			keep = append(keep, e)
		}
	}
	m.log = keep
	return n, nil
}

// ---- LeaseRegistry (shared lease metadata; never key material) ----

type memLease struct {
	exp    time.Time
	source string
}

var _ LeaseRegistry = (*MemDB)(nil)

func (m *MemDB) PutLeaseMeta(_ context.Context, userID, connID string, exp time.Time, source string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.leases == nil {
		m.leases = map[[2]string]memLease{}
	}
	m.leases[[2]string{userID, connID}] = memLease{exp, source}
	return nil
}

func (m *MemDB) GetLeaseMeta(_ context.Context, userID, connID string) (time.Time, string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[[2]string{userID, connID}]
	return l.exp, l.source, ok, nil
}

func (m *MemDB) DropLeaseMeta(_ context.Context, userID, connID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.leases, [2]string{userID, connID})
	return nil
}

func (m *MemDB) CountLeaseMeta(_ context.Context, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, l := range m.leases {
		if now.Before(l.exp) {
			n++
		}
	}
	return n, nil
}
