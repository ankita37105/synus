// Package skills indexes the SKILL.md skill folders shipped with Synus and
// exposes them to the hub's cloud agent as three read-only tools (find_skills,
// load_skill, read_skill_file). Nothing from a skill directory is ever
// executed: skills are text the model reads.
package skills

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Limits.
const (
	MaxSkillMD   = 64 * 1024 // SKILL.md files larger than this are skipped at load
	MaxBody      = 24 * 1024 // load_skill returns at most this much of the body
	MaxFileBytes = 64 * 1024 // read_skill_file cap
	MaxListed    = 80        // other files listed by load_skill
	MaxResults   = 8         // find_skills results
)

var (
	errTooBig        = errors.New("SKILL.md is larger than 64 KB")
	errNoFrontmatter = errors.New("missing or unterminated YAML frontmatter")
	errNoDescription = errors.New("frontmatter has no description")
)

// Skill is one indexed skill. Only metadata is kept in memory; bodies are read
// from disk on demand.
type Skill struct {
	Name        string // unique key; the folder path if the frontmatter name collides
	Description string
	Category    string // folder path above the skill, "/" separated ("" at the root)
	Tags        []string
	Size        int64 // bytes of SKILL.md

	rel string // skill folder relative to the root, "/" separated
	dir string // absolute skill folder
	tf  map[string]float64
	len float64
}

// Index is the loaded, immutable skill catalog. A nil *Index is valid and empty.
type Index struct {
	root    string
	skills  []*Skill
	byName  map[string]*Skill
	avgLen  float64
	df      map[string]int
	skipped int
}

// Len is the number of indexed skills.
func (ix *Index) Len() int {
	if ix == nil {
		return 0
	}
	return len(ix.skills)
}

// Skipped is the number of SKILL.md files that could not be indexed.
func (ix *Index) Skipped() int {
	if ix == nil {
		return 0
	}
	return ix.skipped
}

// Get looks a skill up by name (case-insensitive) or by folder path.
func (ix *Index) Get(name string) (*Skill, bool) {
	if ix == nil {
		return nil, false
	}
	name = strings.TrimSpace(name)
	if s, ok := ix.byName[strings.ToLower(name)]; ok {
		return s, true
	}
	p := strings.Trim(strings.ReplaceAll(name, "\\", "/"), "/")
	s, ok := ix.byName[strings.ToLower(p)]
	return s, ok
}

// ResolveDir picks the skills directory: dir if set, else /app/skills when it
// exists (the image), else ../agent/overlay/skills (local dev from engine-go).
// It returns "" when nothing exists.
func ResolveDir(dir string) string {
	cands := []string{strings.TrimSpace(dir)}
	if cands[0] == "" {
		cands = []string{"/app/skills", filepath.Join("..", "agent", "overlay", "skills"), filepath.Join("agent", "overlay", "skills")}
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return ""
}

// Load indexes every folder under dir that has a SKILL.md. Broken skills
// (unreadable, oversized, bad frontmatter, no description) are skipped and
// logged; symlinks are never followed. An empty dir yields an empty index.
func Load(dir string) (*Index, error) {
	ix := &Index{byName: map[string]*Skill{}, df: map[string]int{}}
	if dir == "" {
		return ix, nil
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return ix, err
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		if err == nil {
			err = errors.New("not a directory")
		}
		return ix, err
	}
	ix.root = root
	var found []*Skill
	var tagFiles []string

	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil // unreadable entry: skip
		}
		if d.IsDir() {
			if p != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == tagsFile && d.Type().IsRegular() {
			tagFiles = append(tagFiles, p)
			return nil
		}
		if d.Name() != "SKILL.md" || !d.Type().IsRegular() {
			return nil
		}
		sk, err := readSkill(root, p)
		if err != nil {
			ix.skipped++
			log.Printf("skills: skip %s: %v", p, err)
			return nil
		}
		found = append(found, sk)
		return nil
	})
	mergeExtraTags(found, tagFiles)
	// Shallow skills claim a plain name first; deeper duplicates are addressed
	// by folder path.
	sort.SliceStable(found, func(i, j int) bool {
		di, dj := strings.Count(found[i].rel, "/"), strings.Count(found[j].rel, "/")
		if di != dj {
			return di < dj
		}
		return found[i].rel < found[j].rel
	})
	for _, sk := range found {
		ix.add(sk)
	}
	sort.Slice(ix.skills, func(i, j int) bool { return ix.skills[i].rel < ix.skills[j].rel })
	ix.finish()
	log.Printf("skills: indexed %d skills from %s (%d skipped)", len(ix.skills), root, ix.skipped)
	return ix, nil
}

func skipDir(name string) bool {
	switch name {
	case "__pycache__", "node_modules", ".git":
		return true
	}
	return false
}

func readSkill(root, file string) (*Skill, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxSkillMD+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSkillMD {
		return nil, errTooBig
	}
	fm, _, err := splitFrontmatter(data)
	if err != nil {
		return nil, err
	}
	m, err := parseMeta(fm)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(file)
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return nil, err
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		rel = ""
	}
	if m.Description == "" {
		return nil, errNoDescription
	}
	name := m.Name
	if name == "" {
		name = filepath.Base(dir)
	}
	cat := ""
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		cat = rel[:i]
	}
	return &Skill{
		Name: name, Description: strings.Join(strings.Fields(m.Description), " "), Category: cat,
		Tags: m.Tags, Size: int64(len(data)), rel: rel, dir: dir,
	}, nil
}

func (ix *Index) add(s *Skill) {
	key := strings.ToLower(s.Name)
	if _, dup := ix.byName[key]; dup {
		s.Name = s.rel // disambiguate by folder path
		key = strings.ToLower(s.Name)
		if s.rel == "" || ix.byName[key] != nil {
			ix.skipped++
			return
		}
	}
	ix.byName[key] = s
	if s.rel != "" && ix.byName[strings.ToLower(s.rel)] == nil {
		ix.byName[strings.ToLower(s.rel)] = s
	}
	ix.skills = append(ix.skills, s)
}

type meta struct {
	Name        string
	Description string
	Tags        []string
}

func parseMeta(fm []byte) (meta, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(fm, &raw); err != nil {
		return meta{}, err
	}
	if raw == nil {
		return meta{}, errNoDescription
	}
	return meta{Name: str(raw["name"]), Description: str(raw["description"]), Tags: collectTags(raw, 0)}, nil
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// collectTags gathers "tags" lists from the top level and nested metadata maps
// (for example metadata.hermes.tags).
func collectTags(m map[string]any, depth int) []string {
	var out []string
	for k, v := range m {
		isTags := strings.EqualFold(k, "tags") || strings.EqualFold(k, "keywords")
		switch x := v.(type) {
		case []any:
			if isTags {
				for _, e := range x {
					if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
						out = append(out, strings.TrimSpace(s))
					}
				}
			}
		case string:
			if isTags {
				for _, e := range strings.Split(x, ",") {
					if s := strings.TrimSpace(e); s != "" {
						out = append(out, s)
					}
				}
			}
		case map[string]any:
			if depth < 3 {
				out = append(out, collectTags(x, depth+1)...)
			}
		}
	}
	sort.Strings(out)
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

// splitFrontmatter returns the YAML between the leading "---" lines and the
// markdown body after them.
func splitFrontmatter(b []byte) (fm, body []byte, err error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(b, []byte("---\n")) {
		return nil, nil, errNoFrontmatter
	}
	rest := b[4:]
	// Find a line that is exactly "---".
	pos := 0
	for pos <= len(rest) {
		nl := bytes.IndexByte(rest[pos:], '\n')
		line := rest[pos:]
		if nl >= 0 {
			line = rest[pos : pos+nl]
		}
		if string(bytes.TrimRight(line, " \t")) == "---" {
			fm = rest[:pos]
			if nl >= 0 {
				body = rest[pos+nl+1:]
			}
			return fm, body, nil
		}
		if nl < 0 {
			break
		}
		pos += nl + 1
	}
	return nil, nil, errNoFrontmatter
}

// tagsFile lists extra search tags by skill name for skills whose SKILL.md is
// kept unmodified (third-party community skills).
const tagsFile = "TAGS.yaml"

// mergeExtraTags adds the tags from every TAGS.yaml (map of skill name to a
// list of tags) to the skills with that name. Bad files are logged and skipped.
func mergeExtraTags(found []*Skill, files []string) {
	if len(files) == 0 {
		return
	}
	extra := map[string][]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || len(b) > 256<<10 {
			continue
		}
		var m map[string][]string
		if err := yaml.Unmarshal(b, &m); err != nil {
			log.Printf("skills: skip %s: %v", f, err)
			continue
		}
		for name, tags := range m {
			extra[name] = append(extra[name], tags...)
		}
	}
	for _, sk := range found {
		add := extra[sk.Name]
		if len(add) == 0 {
			continue
		}
		have := map[string]bool{}
		for _, t := range sk.Tags {
			have[strings.ToLower(t)] = true
		}
		for _, t := range add {
			t = strings.TrimSpace(t)
			if t != "" && !have[strings.ToLower(t)] && len(sk.Tags) < 60 {
				have[strings.ToLower(t)] = true
				sk.Tags = append(sk.Tags, t)
			}
		}
	}
}
