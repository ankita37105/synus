package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Tool is one agent tool over the index. It is independent of the agent
// packages; the wiring adapts it.
type Tool struct {
	Name        string
	Description string
	Params      json.RawMessage // JSON Schema (object)
	Run         func(ctx context.Context, args json.RawMessage) (string, error)
}

// Guidance is the instruction the cloud agent needs about skills. It is part
// of the find_skills description (the cloud agent has no extra-instructions
// hook).
const Guidance = "Before a non-trivial task, call find_skills; follow the loaded skill's steps. " +
	"Skills that require running shell commands, installing packages or a server cannot run here: " +
	"use your built-in tools (web_search, fetch_url, create_file) instead, or suggest the user connect a server."

// Tools returns find_skills, load_skill and read_skill_file. It returns nil
// for an empty index, so the agent never advertises tools that cannot help.
func (ix *Index) Tools() []Tool {
	if ix.Len() == 0 {
		return nil
	}
	return []Tool{
		{
			Name: "find_skills",
			Description: "Search the library of " + fmt.Sprint(ix.Len()) + " expert skills (step-by-step playbooks for documents, slides, SEO, writing, research, data and more) " +
				"and return the best matches with a one-line description. " + Guidance,
			Params: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"What you are about to do, in a few words (e.g. \"seo audit\", \"cover letter\")"}},"required":["query"],"additionalProperties":false}`),
			Run:    ix.runFind,
		},
		{
			Name:        "load_skill",
			Description: "Load a skill's instructions (SKILL.md) by the exact name returned by find_skills. Also lists the skill's other files, which read_skill_file can read.",
			Params:      json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Skill name from find_skills"}},"required":["name"],"additionalProperties":false}`),
			Run:         ix.runLoad,
		},
		{
			Name:        "read_skill_file",
			Description: "Read a text file that belongs to a skill (a reference, template or checklist mentioned in its SKILL.md), by path relative to the skill folder.",
			Params:      json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Skill name"},"path":{"type":"string","description":"File path inside the skill, e.g. references/checklist.md"}},"required":["name","path"],"additionalProperties":false}`),
			Run:         ix.runRead,
		},
	}
}

func (ix *Index) runFind(_ context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Query) == "" {
		return "", errors.New("query is required")
	}
	hits := ix.Search(a.Query, MaxResults)
	if len(hits) == 0 {
		return "No matching skills. Continue with your built-in tools.", nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Top %d skills for %q (call load_skill with the name):\n", len(hits), a.Query)
	for _, h := range hits {
		fmt.Fprintf(&sb, "- %s: %s\n", h.Skill.Name, oneLine(h.Skill.Description, 220))
	}
	return sb.String(), nil
}

func (ix *Index) runLoad(_ context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Name) == "" {
		return "", errors.New("name is required")
	}
	s, ok := ix.Get(a.Name)
	if !ok {
		return "", fmt.Errorf("no skill named %q: use find_skills to get a valid name", a.Name)
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "SKILL.md"))
	if err != nil || len(data) > MaxSkillMD {
		return "", errors.New("the skill could not be read")
	}
	_, body, err := splitFrontmatter(data)
	if err != nil {
		return "", errors.New("the skill could not be read")
	}
	text := string(bytes.ToValidUTF8(body, []byte("�")))
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Skill: %s\n\n", s.Name)
	sb.WriteString(clipUTF8(text, MaxBody))
	files := s.otherFiles()
	if len(files) > 0 {
		sb.WriteString("\n\n---\nOther files in this skill (read with read_skill_file):\n")
		for _, f := range files {
			sb.WriteString("- " + f + "\n")
		}
	}
	return sb.String(), nil
}

// clipUTF8 cuts s to max bytes at a rune boundary and appends a truncation
// note when it did.
func clipUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n\n[truncated: showing the first %d of %d bytes]", cut, len(s))
}

// otherFiles lists the skill's regular files other than SKILL.md, relative and
// "/" separated, without descending into other skills or caches.
func (s *Skill) otherFiles() []string {
	var out []string
	more := false
	_ = filepath.WalkDir(s.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != s.dir {
				if skipDir(d.Name()) {
					return filepath.SkipDir
				}
				if _, err := os.Lstat(filepath.Join(p, "SKILL.md")); err == nil {
					return filepath.SkipDir // a different skill
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || (p == filepath.Join(s.dir, "SKILL.md")) {
			return nil
		}
		if len(out) >= MaxListed {
			more = true
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(s.dir, p)
		if err != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(out)
	if more {
		out = append(out, fmt.Sprintf("... (more files not listed; %d shown)", MaxListed))
	}
	return out
}

func (ix *Index) runRead(_ context.Context, args json.RawMessage) (string, error) {
	var a struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Path) == "" {
		return "", errors.New("name and path are required")
	}
	s, ok := ix.Get(a.Name)
	if !ok {
		return "", fmt.Errorf("no skill named %q: use find_skills to get a valid name", a.Name)
	}
	return s.readFile(a.Path)
}

var binaryExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".pdf": true, ".zip": true,
	".gz": true, ".tar": true, ".tgz": true, ".xz": true, ".bz2": true, ".7z": true, ".so": true, ".dll": true,
	".exe": true, ".bin": true, ".pyc": true, ".woff": true, ".woff2": true, ".ttf": true, ".otf": true,
	".mp3": true, ".mp4": true, ".mov": true, ".wav": true, ".docx": true, ".xlsx": true, ".pptx": true, ".db": true,
}

var errBadPath = errors.New("path must be a relative file path inside the skill folder")

// readFile returns a text file inside the skill folder. It rejects absolute
// paths, "..", symlinks that leave the folder, non-regular files and binary
// content.
func (s *Skill) readFile(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.ContainsRune(rel, 0) || strings.Contains(rel, "\\") || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", errBadPath
	}
	for _, part := range strings.Split(rel, "/") {
		if part == ".." {
			return "", errBadPath
		}
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || strings.HasPrefix(clean, "..") {
		return "", errBadPath
	}
	if binaryExt[strings.ToLower(filepath.Ext(clean))] {
		return "", errors.New("only text files can be read")
	}
	full := filepath.Join(s.dir, clean)
	realDir, err := filepath.EvalSymlinks(s.dir)
	if err != nil {
		return "", errors.New("file not found")
	}
	realFull, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", errors.New("file not found")
	}
	if r, err := filepath.Rel(realDir, realFull); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", errBadPath
	}
	st, err := os.Stat(realFull)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("file not found")
	}
	f, err := os.Open(realFull)
	if err != nil {
		return "", errors.New("file not found")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return "", errors.New("file could not be read")
	}
	truncated := len(data) > MaxFileBytes
	if truncated {
		data = data[:MaxFileBytes]
	}
	probe := data
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	if bytes.IndexByte(probe, 0) >= 0 {
		return "", errors.New("only text files can be read")
	}
	if truncated {
		for i := 0; i < utf8.UTFMax && len(data) > 0 && !utf8.Valid(data); i++ {
			data = data[:len(data)-1] // drop a cut multi-byte rune
		}
	}
	out := string(bytes.ToValidUTF8(data, []byte("�")))
	if truncated {
		out += fmt.Sprintf("\n\n[truncated: showing the first %d of %d bytes]", len(data), st.Size())
	}
	return out, nil
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
