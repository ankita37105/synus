package envelope

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/synus/link/internal/fsutil"
)

// ErrReplay is returned for an envelope older than the last accepted one for its id.
var ErrReplay = errors.New("envelope is older than the last accepted one for this secret (replay)")

// Record is the replay state of one secret id.
type Record struct {
	TS      int64  `json:"ts"`
	Kind    string `json:"kind"`
	Deleted bool   `json:"deleted,omitempty"`
}

// Replay persists the last accepted envelope ts per id (0600, in the link state dir).
// A delete keeps a tombstone so the hub cannot resurrect a deleted secret by
// re-sending its last envelope.
type Replay struct {
	Path string

	mu     sync.Mutex
	loaded bool
	m      map[string]Record
}

func (r *Replay) load() error {
	if r.loaded {
		return nil
	}
	r.m = map[string]Record{}
	b, err := os.ReadFile(r.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read replay state: %w", err)
	default:
		if err := json.Unmarshal(b, &r.m); err != nil {
			return fmt.Errorf("corrupt replay state: %w", err)
		}
	}
	r.loaded = true
	return nil
}

func (r *Replay) save() error {
	b, err := json.Marshal(r.m)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(r.Path, b, 0o600)
}

// Check returns ErrReplay if e must be refused. Equal ts is accepted (idempotent
// re-delivery after a lost ack) unless the secret was deleted at that ts or later.
func (r *Replay) Check(e *Envelope) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.load(); err != nil {
		return err
	}
	rec, ok := r.m[e.ID]
	if !ok {
		return nil
	}
	if e.TS < rec.TS || (rec.Deleted && e.TS <= rec.TS) {
		return ErrReplay
	}
	return nil
}

// Accept records e as the latest envelope for its id. Call only after it was stored.
func (r *Replay) Accept(e *Envelope) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.load(); err != nil {
		return err
	}
	if rec, ok := r.m[e.ID]; ok && rec.TS > e.TS {
		return ErrReplay
	}
	r.m[e.ID] = Record{TS: e.TS, Kind: e.Kind}
	return r.save()
}

// Kind returns the kind last accepted for id ("" if unknown or deleted).
func (r *Replay) Kind(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.load() != nil {
		return ""
	}
	rec := r.m[id]
	if rec.Deleted {
		return ""
	}
	return rec.Kind
}

// Deleted leaves a tombstone for id at its last ts.
func (r *Replay) Deleted(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.load(); err != nil {
		return err
	}
	rec, ok := r.m[id]
	if !ok {
		return nil
	}
	rec.Deleted = true
	r.m[id] = rec
	return r.save()
}

// Reset forgets everything (uninstall).
func (r *Replay) Reset() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m, r.loaded = map[string]Record{}, true
	err := os.Remove(r.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
