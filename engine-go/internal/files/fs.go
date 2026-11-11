package files

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// FS stores files as <root>/<user>/<id> with an <id>.json metadata sidecar.
type FS struct {
	root string
	mu   sync.Mutex // serialises quota check + write
	// maxUser overrides MaxUserBytes (tests).
	maxUser int64
}

var _ Store = (*FS)(nil)

// NewFS returns a store rooted at dir (created on first write).
func NewFS(dir string) *FS { return &FS{root: dir, maxUser: MaxUserBytes} }

// WithUserQuota sets a smaller per-user quota (used by tests).
func (s *FS) WithUserQuota(n int64) *FS { s.maxUser = n; return s }

type meta struct {
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
	TaskID    string `json:"task_id,omitempty"`
	ThreadID  string `json:"thread_id,omitempty"`
}

func (s *FS) userDir(userID string) (string, error) {
	if !ValidID(userID) {
		return "", ErrNotFound
	}
	return filepath.Join(s.root, userID), nil
}

func (s *FS) Put(_ context.Context, f File, data []byte) (File, error) {
	f, err := prepare(f, len(data))
	if err != nil {
		return File{}, err
	}
	dir, err := s.userDir(f.UserID)
	if err != nil {
		return File{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return File{}, err
	}
	used, err := usage(dir)
	if err != nil {
		return File{}, err
	}
	if used+f.Size > s.maxUser {
		return File{}, ErrQuota
	}
	m, _ := json.Marshal(meta{Name: f.Name, Mime: f.Mime, Size: f.Size, CreatedAt: f.CreatedAt.Unix(), TaskID: f.TaskID, ThreadID: f.ThreadID})
	if err := os.WriteFile(filepath.Join(dir, f.ID), data, 0o600); err != nil {
		return File{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, f.ID+".json"), m, 0o600); err != nil {
		_ = os.Remove(filepath.Join(dir, f.ID))
		return File{}, err
	}
	return f, nil
}

func usage(dir string) (int64, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, e := range ents {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if info, err := e.Info(); err == nil {
			n += info.Size()
		}
	}
	return n, nil
}

func readMeta(userID, dir, id string) (File, error) {
	raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return File{}, ErrNotFound
	}
	var m meta
	if json.Unmarshal(raw, &m) != nil {
		return File{}, ErrNotFound
	}
	return File{ID: id, UserID: userID, Name: m.Name, Mime: m.Mime, Size: m.Size,
		CreatedAt: time.Unix(m.CreatedAt, 0).UTC(), TaskID: m.TaskID, ThreadID: m.ThreadID}, nil
}

func (s *FS) Get(_ context.Context, userID, id string) (File, []byte, error) {
	dir, err := s.userDir(userID)
	if err != nil || !ValidID(id) {
		return File{}, nil, ErrNotFound
	}
	f, err := readMeta(userID, dir, id)
	if err != nil {
		return File{}, nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, id))
	if err != nil {
		return File{}, nil, ErrNotFound
	}
	return f, data, nil
}

func (s *FS) List(_ context.Context, userID, threadID string) ([]File, error) {
	dir, err := s.userDir(userID)
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []File{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range ents {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		f, err := readMeta(userID, dir, strings.TrimSuffix(name, ".json"))
		if err != nil || (threadID != "" && f.ThreadID != threadID) {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *FS) Delete(_ context.Context, userID, id string) error {
	dir, err := s.userDir(userID)
	if err != nil || !ValidID(id) {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(filepath.Join(dir, id+".json")); err != nil {
		return ErrNotFound
	}
	_ = os.Remove(filepath.Join(dir, id))
	return os.Remove(filepath.Join(dir, id+".json"))
}

// DeleteUser removes the user's whole directory under the store lock so it
// cannot interleave with a Put.
func (s *FS) DeleteUser(_ context.Context, userID string) error {
	dir, err := s.userDir(userID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return os.RemoveAll(dir)
}
