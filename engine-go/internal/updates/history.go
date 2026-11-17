package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Release history: every release the hub serves is also copied into
// <volume>/history/<id>/ (bundle, link binaries, manifest.json), the newest
// Keep of them are kept, and the hub can be pinned to an older one (rollback).
// A pin ends by itself as soon as a newer release is published, so a fixed
// deploy is rolled out without anyone having to un-pin.
//
//	<volume>/history/index.json   [{id, agent_version, link_version, added_at}], newest first
//	<volume>/history/pinned.json  {id, latest}: serve release id while the latest is still `latest`
//	<volume>/history/<id>/...     one archived release

// HistoryDirName is the sub-directory of the bundle volume that holds old releases.
const HistoryDirName = "history"

// DefaultKeep is how many releases the history keeps when Source.Keep is 0.
const DefaultKeep = 3

// Errors returned by the history operations.
var (
	ErrNoHistory  = errors.New("updates: no release history (the bundle volume is not set)")
	ErrNoPrevious = errors.New("updates: no previous release to roll back to")
	ErrNotInStore = errors.New("updates: release not in the history")
)

// HistoryEntry is one archived release.
type HistoryEntry struct {
	ID           string `json:"id"`
	AgentVersion string `json:"agent_version"`
	LinkVersion  string `json:"link_version"`
	AddedAt      int64  `json:"added_at"`
	// Set by History: Latest is the newest published release, Active the one being served.
	Latest bool `json:"latest,omitempty"`
	Active bool `json:"active,omitempty"`
}

type pinFile struct {
	ID     string `json:"id"`
	Latest string `json:"latest"`
}

// ReleaseID names a release by both component versions.
func ReleaseID(m Manifest) string {
	return m.Agent.Version + "__" + m.Link.Version
}

func historyDir(volume string) string { return filepath.Join(volume, HistoryDirName) }

func (s *Source) keep() int {
	if s.Keep > 0 {
		return s.Keep
	}
	return DefaultKeep
}

// resolve applies the history to the latest release: it archives latest and,
// while a pin for it is in place, returns the pinned release instead.
func (s *Source) resolve(volume string, latest Release) Release {
	if volume == "" {
		return latest
	}
	s.hmu.Lock()
	defer s.hmu.Unlock()
	p, ok := readPin(volume)
	if ok && p.Latest != ReleaseID(latest.Manifest) {
		// A newer release was published after the rollback: the pin ends.
		_ = os.Remove(filepath.Join(historyDir(volume), "pinned.json"))
		ok = false
	}
	if err := s.archiveLocked(volume, latest); err != nil {
		s.logOnce("archive", fmt.Sprintf("updates: release history: %v", err))
		return latest
	}
	if !ok || p.ID == ReleaseID(latest.Manifest) {
		return latest
	}
	r, err := s.loadDir(filepath.Join(historyDir(volume), p.ID))
	if err != nil {
		s.logOnce("pin", fmt.Sprintf("updates: pinned release %s: %v", p.ID, err))
		return latest
	}
	r.Pinned = true
	return r
}

func (s *Source) logOnce(key, msg string) {
	if s.logged == nil {
		s.logged = map[string]string{}
	}
	if s.logged[key] == msg {
		return
	}
	s.logged[key] = msg
	log.Print(msg)
}

func readPin(volume string) (pinFile, bool) {
	b, err := os.ReadFile(filepath.Join(historyDir(volume), "pinned.json"))
	if err != nil {
		return pinFile{}, false
	}
	var p pinFile
	if json.Unmarshal(b, &p) != nil || !SafeName(p.ID) {
		return pinFile{}, false
	}
	return p, true
}

func readIndex(volume string) []HistoryEntry {
	b, err := os.ReadFile(filepath.Join(historyDir(volume), "index.json"))
	if err != nil {
		return nil
	}
	var idx []HistoryEntry
	if json.Unmarshal(b, &idx) != nil {
		return nil
	}
	out := idx[:0]
	for _, e := range idx {
		if SafeName(e.ID) {
			out = append(out, e)
		}
	}
	return out
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// archiveLocked copies r into the history unless it is already there, then prunes.
func (s *Source) archiveLocked(volume string, r Release) error {
	id := ReleaseID(r.Manifest)
	if !SafeName(id) {
		return fmt.Errorf("release id %q is not a safe name", id)
	}
	hd := historyDir(volume)
	dst := filepath.Join(hd, id)
	idx := readIndex(volume)
	for _, e := range idx {
		if e.ID == id && hasManifest(dst) {
			return nil
		}
	}
	if r.Dir != dst && !hasManifest(dst) {
		if err := os.MkdirAll(hd, 0o755); err != nil {
			return err
		}
		tmp := dst + ".partial"
		_ = os.RemoveAll(tmp)
		if err := os.MkdirAll(tmp, 0o755); err != nil {
			return err
		}
		for _, name := range releaseFiles(r.Manifest) {
			if err := copyFile(filepath.Join(r.Dir, name), filepath.Join(tmp, name)); err != nil {
				_ = os.RemoveAll(tmp)
				return err
			}
		}
		// install.sh travels with the release when the source has one (it is served beside it).
		if _, err := os.Stat(filepath.Join(r.Dir, "install.sh")); err == nil {
			_ = copyFile(filepath.Join(r.Dir, "install.sh"), filepath.Join(tmp, "install.sh"))
		}
		if err := writeJSON(filepath.Join(tmp, "manifest.json"), r.Manifest); err != nil {
			_ = os.RemoveAll(tmp)
			return err
		}
		_ = os.RemoveAll(dst)
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.RemoveAll(tmp)
			return err
		}
	}
	kept := []HistoryEntry{{ID: id, AgentVersion: r.Manifest.Agent.Version, LinkVersion: r.Manifest.Link.Version, AddedAt: time.Now().Unix()}}
	for _, e := range idx {
		if e.ID != id {
			kept = append(kept, e)
		}
	}
	pinned := ""
	if p, ok := readPin(volume); ok {
		pinned = p.ID
	}
	var drop []HistoryEntry
	if len(kept) > s.keep() {
		rest := kept[s.keep():]
		kept = kept[:s.keep()]
		for _, e := range rest {
			if e.ID == pinned {
				kept = append(kept, e)
				continue
			}
			drop = append(drop, e)
		}
	}
	if err := writeJSON(filepath.Join(hd, "index.json"), kept); err != nil {
		return err
	}
	for _, e := range drop {
		_ = os.RemoveAll(filepath.Join(hd, e.ID))
	}
	return nil
}

func releaseFiles(m Manifest) []string {
	var names []string
	if m.Agent.File != "" {
		names = append(names, m.Agent.File)
	}
	for _, f := range []*File{m.Link.LinuxAmd64, m.Link.LinuxArm64} {
		if f != nil && f.File != "" {
			names = append(names, f.File)
		}
	}
	return names
}

func copyFile(src, dst string) error {
	if !SafeName(filepath.Base(src)) {
		return errors.New("unsafe file name")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// latest loads the newest published release (volume manifest, else builtin).
func (s *Source) latest(volume, builtin string) (Release, error) {
	dir := Dir(volume, builtin)
	if dir == "" {
		return Release{}, ErrNoRelease
	}
	return s.loadDir(dir)
}

// History lists the archived releases, newest first, marking the latest and
// the active (served) one.
func (s *Source) History(volume, builtin string) ([]HistoryEntry, error) {
	if volume == "" {
		return nil, ErrNoHistory
	}
	active, err := s.Load(volume, builtin) // also archives the latest release
	if err != nil {
		return nil, err
	}
	latest, err := s.latest(volume, builtin)
	if err != nil {
		return nil, err
	}
	s.hmu.Lock()
	defer s.hmu.Unlock()
	idx := readIndex(volume)
	aid, lid := ReleaseID(active.Manifest), ReleaseID(latest.Manifest)
	for i := range idx {
		idx[i].Active = idx[i].ID == aid
		idx[i].Latest = idx[i].ID == lid
	}
	return idx, nil
}

// Rollback pins the release published before the one being served. The scheduler
// then offers that version to every node (a version difference is an update).
func (s *Source) Rollback(volume, builtin string) (HistoryEntry, error) {
	idx, err := s.History(volume, builtin)
	if err != nil {
		return HistoryEntry{}, err
	}
	for i, e := range idx {
		if e.Active {
			if i+1 >= len(idx) {
				return HistoryEntry{}, ErrNoPrevious
			}
			return s.Pin(volume, builtin, idx[i+1].ID)
		}
	}
	return HistoryEntry{}, ErrNoPrevious
}

// Pin serves the archived release id until a newer release is published (or
// Unpin). Pinning the latest release clears the pin.
func (s *Source) Pin(volume, builtin, id string) (HistoryEntry, error) {
	if volume == "" {
		return HistoryEntry{}, ErrNoHistory
	}
	latest, err := s.latest(volume, builtin)
	if err != nil {
		return HistoryEntry{}, err
	}
	_ = s.resolve(volume, latest) // make sure the latest is archived
	s.hmu.Lock()
	defer s.hmu.Unlock()
	var found *HistoryEntry
	for _, e := range readIndex(volume) {
		if e.ID == id {
			e := e
			found = &e
		}
	}
	if found == nil || !SafeName(id) || !hasManifest(filepath.Join(historyDir(volume), id)) {
		return HistoryEntry{}, ErrNotInStore
	}
	lid := ReleaseID(latest.Manifest)
	if id == lid {
		_ = os.Remove(filepath.Join(historyDir(volume), "pinned.json"))
		return *found, nil
	}
	if err := writeJSON(filepath.Join(historyDir(volume), "pinned.json"), pinFile{ID: id, Latest: lid}); err != nil {
		return HistoryEntry{}, err
	}
	return *found, nil
}

// Unpin returns to serving the latest release.
func (s *Source) Unpin(volume string) error {
	if volume == "" {
		return ErrNoHistory
	}
	s.hmu.Lock()
	defer s.hmu.Unlock()
	err := os.Remove(filepath.Join(historyDir(volume), "pinned.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
