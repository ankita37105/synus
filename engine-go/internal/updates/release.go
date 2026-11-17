// Package updates serves the hub's software releases (agent bundle and
// synus-link binaries) and schedules their rollout to connected nodes
// (docs/SYNUS-API.md, "Updates v3").
package updates

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Errors returned by the release lookups.
var (
	ErrNoRelease      = errors.New("updates: no release published")
	ErrUnknownVersion = errors.New("updates: unknown version")
	ErrNoFile         = errors.New("updates: release file missing")
)

// VersionPattern is the accepted shape of a version string.
var VersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// File names a release artifact and its sha256 (lower-case hex).
type File struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

// AgentRelease is the agent tarball entry.
type AgentRelease struct {
	Version string `json:"version"`
	File    string `json:"file"`
	SHA256  string `json:"sha256"`
}

// LinkRelease is the synus-link entry: one version, one binary per platform.
type LinkRelease struct {
	Version    string `json:"version"`
	LinuxAmd64 *File  `json:"linux-amd64,omitempty"`
	LinuxArm64 *File  `json:"linux-arm64,omitempty"`
}

// Manifest is manifest.json:
// {agent:{version,file,sha256}, link:{version,"linux-amd64":{file,sha256},"linux-arm64":{file,sha256}}}.
type Manifest struct {
	Agent AgentRelease `json:"agent"`
	Link  LinkRelease  `json:"link"`
}

// Platform returns the link binary entry for arch ("amd64" or "arm64").
func (l LinkRelease) Platform(arch string) *File {
	switch arch {
	case "amd64":
		return l.LinuxAmd64
	case "arm64":
		return l.LinuxArm64
	}
	return nil
}

// Release is a loaded manifest with every sha256 filled in.
type Release struct {
	Manifest Manifest
	Dir      string // directory the manifest (and its files) came from
	// Pinned is set when an admin pinned or rolled back to this release; it skips the canary stage.
	Pinned bool
}

// Artifact is a resolved file: path on disk, version and sha256.
type Artifact struct {
	Path, Version, SHA256 string
}

// SafeName reports whether name is a plain base name (no separators, no dot-prefix).
func SafeName(name string) bool {
	return name != "" && name == filepath.Base(name) && !strings.ContainsAny(name, `/\`) && !strings.HasPrefix(name, ".")
}

// Source loads the release from a volume directory (whose manifest.json wins)
// or from the release built into the image. It memoises file hashes.
//
// When volume is set, every release it serves is also archived under
// <volume>/history (see history.go) and a rollback pin is honoured.
type Source struct {
	// Keep is how many releases the history keeps (0: DefaultKeep).
	Keep int

	mu   sync.Mutex
	sums map[string]string

	hmu    sync.Mutex // history directory
	logged map[string]string
}

func hasManifest(dir string) bool {
	if dir == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, "manifest.json"))
	return err == nil && fi.Mode().IsRegular()
}

// Dir picks the directory whose manifest.json is used: volume first, then
// builtin. With neither it returns "".
func Dir(volume, builtin string) string {
	if hasManifest(volume) {
		return volume
	}
	if hasManifest(builtin) {
		return builtin
	}
	return ""
}

// Load reads and validates the manifest. Missing sha256 values are computed
// from the files. ErrNoRelease when no manifest exists.
// With a volume, the latest release is archived in the history and a rollback
// pin (Source.Rollback / Pin) makes Load return the pinned release instead.
func (s *Source) Load(volume, builtin string) (Release, error) {
	latest, err := s.latest(volume, builtin)
	if err != nil {
		return Release{}, err
	}
	return s.resolve(volume, latest), nil
}

// loadDir reads and validates dir/manifest.json.
func (s *Source) loadDir(dir string) (Release, error) {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Release{}, ErrNoRelease
	}
	if err != nil {
		return Release{}, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Release{}, fmt.Errorf("manifest.json: %w", err)
	}
	if m.Agent.Version == "" && m.Link.Version == "" {
		return Release{}, ErrNoRelease
	}
	for _, v := range []string{m.Agent.Version, m.Link.Version} {
		if v != "" && !VersionPattern.MatchString(v) {
			return Release{}, errors.New("manifest.json: invalid version")
		}
	}
	// Path safety: every file name must be a plain base name inside dir.
	names := []string{m.Agent.File}
	for _, f := range []*File{m.Link.LinuxAmd64, m.Link.LinuxArm64} {
		if f != nil {
			names = append(names, f.File)
		}
	}
	for _, n := range names {
		if n != "" && !SafeName(n) {
			return Release{}, errors.New("manifest.json: unsafe file name")
		}
	}
	m.Agent.SHA256 = strings.ToLower(m.Agent.SHA256)
	if m.Agent.File != "" && m.Agent.SHA256 == "" {
		if m.Agent.SHA256, err = s.sumOf(filepath.Join(dir, m.Agent.File)); err != nil {
			return Release{}, err
		}
	}
	for _, f := range []**File{&m.Link.LinuxAmd64, &m.Link.LinuxArm64} {
		if *f == nil {
			continue
		}
		c := **f
		c.SHA256 = strings.ToLower(c.SHA256)
		if c.File != "" && c.SHA256 == "" {
			if c.SHA256, err = s.sumOf(filepath.Join(dir, c.File)); err != nil {
				return Release{}, err
			}
		}
		*f = &c
	}
	return Release{Manifest: m, Dir: dir}, nil
}

func (s *Source) sumOf(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return "", ErrNoFile
	}
	key := fmt.Sprintf("%s|%d|%d", path, fi.Size(), fi.ModTime().UnixNano())
	s.mu.Lock()
	if v, ok := s.sums[key]; ok {
		s.mu.Unlock()
		return v, nil
	}
	s.mu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	s.mu.Lock()
	if s.sums == nil {
		s.sums = map[string]string{}
	}
	s.sums[key] = sum
	s.mu.Unlock()
	return sum, nil
}

func (r Release) artifact(version, file, sum string) (Artifact, error) {
	if file == "" {
		return Artifact{}, ErrNoFile
	}
	p := filepath.Join(r.Dir, file)
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return Artifact{}, ErrNoFile
	}
	return Artifact{Path: p, Version: version, SHA256: sum}, nil
}

// Agent resolves the agent tarball. version "" or "latest" means the manifest's;
// any other value must equal it (ErrUnknownVersion otherwise).
func (r Release) Agent(version string) (Artifact, error) {
	a := r.Manifest.Agent
	if a.Version == "" || a.File == "" {
		return Artifact{}, ErrNoRelease
	}
	if version != "" && version != "latest" && version != a.Version {
		return Artifact{}, ErrUnknownVersion
	}
	return r.artifact(a.Version, a.File, a.SHA256)
}

// Link resolves the synus-link binary of arch.
func (r Release) Link(arch string) (Artifact, error) {
	f := r.Manifest.Link.Platform(arch)
	if r.Manifest.Link.Version == "" || f == nil {
		return Artifact{}, ErrNoFile
	}
	return r.artifact(r.Manifest.Link.Version, f.File, f.SHA256)
}
