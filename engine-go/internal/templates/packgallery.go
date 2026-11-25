package templates

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
)

// The built-in pack gallery. The embedded copy mirrors bot-packs/*.json at
// the repo root. Refresh it with `go generate`; TestPackGalleryInSync fails
// when the two drift apart.
//
//go:generate sh -c "rm -f packgallery/*.json && cp ../../../bot-packs/*.json packgallery/"
//go:embed packgallery/*.json
var packFS embed.FS

var (
	packOnce sync.Once
	packList []Pack
	packErr  error
)

// LoadPacks parses every *.json in fsys (sorted by name). Each must be valid
// and have a slug equal to its file name.
func LoadPacks(fsys fs.FS, dir string) ([]Pack, error) {
	ents, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []Pack
	seen := map[string]bool{}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		p, err := ParsePack(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if want := strings.TrimSuffix(e.Name(), ".json"); p.Slug != want {
			return nil, fmt.Errorf("%s: slug %q must equal the file name", e.Name(), p.Slug)
		}
		if seen[p.Slug] {
			return nil, fmt.Errorf("%s: duplicate slug", e.Name())
		}
		seen[p.Slug] = true
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// PackGallery returns the built-in packs with every starter reference
// resolved to its manifest (a fresh copy each call).
func PackGallery() ([]Pack, error) {
	packOnce.Do(func() { packList, packErr = LoadPacks(packFS, "packgallery") })
	if packErr != nil {
		return nil, packErr
	}
	out := make([]Pack, 0, len(packList))
	for _, p := range packList {
		r, err := p.Resolve()
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// GalleryPack returns one built-in pack by slug (starters resolved).
func GalleryPack(slug string) (Pack, bool) {
	list, err := PackGallery()
	if err != nil {
		return Pack{}, false
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	for _, p := range list {
		if p.Slug == slug {
			return p, true
		}
	}
	return Pack{}, false
}

// GalleryPackSource returns the unresolved pack (references kept), as a source
// for Review/Install, which resolve it themselves.
func GalleryPackSource(slug string) (Pack, bool) {
	p, ok := GalleryPack(slug)
	if !ok {
		return Pack{}, false
	}
	for i := range p.Bots {
		if p.Bots[i].Template != "" {
			p.Bots[i].Bot = nil
		}
	}
	return p, true
}
