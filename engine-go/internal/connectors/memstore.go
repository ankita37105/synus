package connectors

import (
	"bytes"
	"context"
	"sort"
	"sync"
	"time"
)

// MemStore is an in-memory Store for tests.
type MemStore struct {
	mu      sync.Mutex
	conns   map[string]Record // key user|id
	pending map[string]Pending
	clients map[string][]byte
	Audits  []AuditEntry
}

// NewMemStore returns an empty in-memory store.
func NewMemStore() *MemStore {
	return &MemStore{conns: map[string]Record{}, pending: map[string]Pending{}, clients: map[string][]byte{}}
}

func (m *MemStore) PutConnector(_ context.Context, r Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.conns[r.UserID+"|"+r.ID]; ok && r.CreatedAt.IsZero() {
		r.CreatedAt = old.CreatedAt
	}
	r.Blob = append([]byte(nil), r.Blob...)
	m.conns[r.UserID+"|"+r.ID] = r
	return nil
}

func (m *MemStore) UpdateConnector(_ context.Context, r Record, prevBlob []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.conns[r.UserID+"|"+r.ID]
	if !ok || !bytes.Equal(old.Blob, prevBlob) {
		return ErrNotFound
	}
	r.CreatedAt = old.CreatedAt
	r.Blob = append([]byte(nil), r.Blob...)
	m.conns[r.UserID+"|"+r.ID] = r
	return nil
}

func (m *MemStore) GetConnector(_ context.Context, userID, id string) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.conns[userID+"|"+id]
	if !ok {
		return Record{}, ErrNotFound
	}
	return r, nil
}

func (m *MemStore) ListConnectors(_ context.Context, userID string) ([]Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Record
	for _, r := range m.conns {
		if r.UserID == userID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt) || (out[i].CreatedAt.Equal(out[j].CreatedAt) && out[i].ID < out[j].ID)
	})
	return out, nil
}

func (m *MemStore) DeleteConnector(_ context.Context, userID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.conns[userID+"|"+id]; !ok {
		return ErrNotFound
	}
	delete(m.conns, userID+"|"+id)
	return nil
}

func (m *MemStore) PutPending(_ context.Context, p Pending) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := p.ExpiresAt.Add(-PendingTTL) // the flow's creation time, on the manager's clock
	for k, o := range m.pending {
		if o.ExpiresAt.Before(now) {
			delete(m.pending, k)
		}
	}
	m.pending[p.Key] = p
	var mine []Pending
	for _, o := range m.pending {
		if o.UserID == p.UserID {
			mine = append(mine, o)
		}
	}
	if len(mine) > MaxPendingPerUser {
		sort.Slice(mine, func(i, j int) bool { return mine[i].ExpiresAt.After(mine[j].ExpiresAt) })
		for _, o := range mine[MaxPendingPerUser:] {
			delete(m.pending, o.Key)
		}
	}
	return nil
}

// PendingCount returns the number of stored pending flows (tests).
func (m *MemStore) PendingCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

func (m *MemStore) TakePending(_ context.Context, key string, now time.Time) (Pending, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, p := range m.pending {
		if p.ExpiresAt.Before(now) {
			delete(m.pending, k)
		}
	}
	p, ok := m.pending[key]
	if !ok {
		return Pending{}, ErrNotFound
	}
	delete(m.pending, key)
	return p, nil
}

func (m *MemStore) PutClient(_ context.Context, userID, server string, blob []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clients[userID+"|"+server] = append([]byte(nil), blob...)
	return nil
}

func (m *MemStore) GetClient(_ context.Context, userID, server string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.clients[userID+"|"+server]
	if !ok {
		return nil, ErrNotFound
	}
	return b, nil
}

func (m *MemStore) AddAudit(_ context.Context, e AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Audits = append(m.Audits, e)
	return nil
}
