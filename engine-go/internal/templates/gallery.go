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

// The built-in gallery. The embedded copy mirrors bot-templates/*.json at the
// repo root (go:embed cannot reach outside the module). Refresh it with `go
// generate`; TestGalleryInSync fails when the two drift apart.
//
//go:generate sh -c "rm -f gallery/*.json && cp ../../../bot-templates/*.json gallery/"
//go:embed gallery/*.json
var galleryFS embed.FS

var (
	galleryOnce sync.Once
	gallery     []Manifest
	galleryErr  error
)

// LoadGallery parses every *.json in fsys (sorted by category, then name).
// Each must be valid and have a slug equal to its file name.
func LoadGallery(fsys fs.FS, dir string) ([]Manifest, error) {
	ents, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []Manifest
	seen := map[string]bool{}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		m, err := Parse(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		want := strings.TrimSuffix(e.Name(), ".json")
		if m.Slug != want {
			return nil, fmt.Errorf("%s: slug %q must equal the file name", e.Name(), m.Slug)
		}
		if seen[m.Slug] {
			return nil, fmt.Errorf("%s: duplicate slug", e.Name())
		}
		seen[m.Slug] = true
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return catRank(out[i].Category) < catRank(out[j].Category)
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func catRank(c string) int {
	for i, x := range Categories {
		if x == c {
			return i
		}
	}
	return len(Categories)
}

// Gallery returns the built-in starters (a fresh copy each call).
func Gallery() ([]Manifest, error) {
	galleryOnce.Do(func() { gallery, galleryErr = LoadGallery(galleryFS, "gallery") })
	if galleryErr != nil {
		return nil, galleryErr
	}
	out := make([]Manifest, len(gallery))
	for i, m := range gallery {
		out[i] = m.clone()
	}
	return out, nil
}

// AgentTemplate is one gallery template as list_bots shows it to an agent
// (create_bot's template argument takes the slug).
type AgentTemplate struct {
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Skills      []string `json:"skills,omitempty"`
}

// AgentCatalog lists the gallery templates an agent can start a bot from.
func AgentCatalog() []AgentTemplate {
	list, err := Gallery()
	if err != nil {
		return nil
	}
	out := make([]AgentTemplate, 0, len(list))
	for _, m := range list {
		out = append(out, AgentTemplate{Slug: m.Slug, Name: m.Name, Label: m.Label, Category: m.Category,
			Description: m.Description, Skills: append([]string{}, m.Skills...)})
	}
	return out
}

// GalleryTemplate returns one starter by slug.
func GalleryTemplate(slug string) (Manifest, bool) {
	list, err := Gallery()
	if err != nil {
		return Manifest{}, false
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	for _, m := range list {
		if m.Slug == slug {
			return m, true
		}
	}
	return Manifest{}, false
}

func (m Manifest) clone() Manifest {
	c := m
	c.Memories = append([]Memory{}, m.Memories...)
	c.Skills = append([]string{}, m.Skills...)
	c.Connectors = append([]string{}, m.Connectors...)
	c.Routines = append([]Routine{}, m.Routines...)
	return c
}
