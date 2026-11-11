package skills

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skill(name, desc, tags, body string) string {
	return "---\nname: " + name + "\ndescription: \"" + desc + "\"\nmetadata:\n  hermes:\n    tags: [" + tags + "]\n---\n\n" + body + "\n"
}

func fixture(t *testing.T) string {
	root := t.TempDir()
	write(t, root, "docs/pptx-deck/SKILL.md", skill("pptx-deck", "Build a PowerPoint presentation with slides, speaker notes and a clean layout.", "slides, presentation, powerpoint, deck", "# Deck\n\nStep 1: outline the slides."))
	write(t, root, "seo/seo-audit/SKILL.md", skill("seo-audit", "Audit a website for technical and on-page SEO problems and prioritise fixes.", "seo, audit, crawl, ranking", "# SEO audit\n\nSee references/checklist.md"))
	write(t, root, "seo/seo-audit/references/checklist.md", "- titles\n- meta\n")
	write(t, root, "seo/seo-audit/assets/logo.png", "\x89PNG\x00\x01")
	write(t, root, "seo/seo-audit/scripts/crawl.py", "print('never run')\n")
	write(t, root, "writing/cover-letter/SKILL.md", skill("cover-letter", "Write a tailored cover letter for a job application from a CV and a job posting.", "cover letter, job, application, resume", "# Cover letter\n\nOpen strong."))
	write(t, root, "writing/blog-post/SKILL.md", skill("blog-post", "Draft an engaging blog article with a hook, headings and a call to action.", "blog, article, content", "# Blog"))
	write(t, root, "finance/budget/SKILL.md", skill("budget", "Create a monthly household budget spreadsheet with categories.", "budget, spreadsheet, money", "# Budget"))
	write(t, root, "community/repo-a/seo-audit/SKILL.md", skill("seo-audit", "Another SEO audit flow.", "seo", "# Dup"))
	return root
}

func TestLoadGoodAndBroken(t *testing.T) {
	root := fixture(t)
	write(t, root, "bad/nofm/SKILL.md", "# no frontmatter\n")
	write(t, root, "bad/badyaml/SKILL.md", "---\nname: [unclosed\ndescription: x: y: : :\n---\nbody")
	write(t, root, "bad/unterminated/SKILL.md", "---\nname: a\ndescription: b\n")
	write(t, root, "bad/nodesc/SKILL.md", "---\nname: nodesc\n---\nbody")
	write(t, root, "bad/huge/SKILL.md", "---\nname: huge\ndescription: big\n---\n"+strings.Repeat("x", MaxSkillMD))
	write(t, root, "docs/__pycache__/SKILL.md", skill("cached", "should be ignored", "x", "b"))
	write(t, root, "noname/SKILL.md", "---\ndescription: Folder name is used\n---\nbody")
	write(t, root, "crlf/crlf-skill/SKILL.md", "---\r\nname: crlf-skill\r\ndescription: windows endings\r\n---\r\nbody\r\n")

	ix, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Len() != 8 { // 6 good fixtures (incl. the duplicate name) + noname + crlf
		t.Errorf("Len = %d, want 8", ix.Len())
	}
	if ix.Skipped() != 5 {
		t.Errorf("Skipped = %d, want 5", ix.Skipped())
	}
	for _, n := range []string{"noname", "crlf-skill", "pptx-deck"} {
		if _, ok := ix.Get(n); !ok {
			t.Errorf("missing %s", n)
		}
	}
	if _, ok := ix.Get("cached"); ok {
		t.Error("__pycache__ must be skipped")
	}
	// Duplicate names stay addressable by folder path.
	a, _ := ix.Get("seo-audit")
	b, ok := ix.Get("community/repo-a/seo-audit")
	if !ok || a == b || a.Description == b.Description {
		t.Errorf("duplicate handling: %v %v", a, b)
	}
	if s, _ := ix.Get("PPTX-Deck"); s == nil || s.Category != "docs" || s.Size == 0 || len(s.Tags) == 0 {
		t.Errorf("pptx-deck = %+v", s)
	}
}

func TestLoadMissingAndNil(t *testing.T) {
	if ix, err := Load(""); err != nil || ix.Len() != 0 {
		t.Errorf("empty dir: %v %v", ix, err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("missing dir should error")
	}
	var ix *Index
	if ix.Len() != 0 || ix.Tools() != nil || ix.Search("x", 3) != nil {
		t.Error("nil index must be empty")
	}
	if ResolveDir(filepath.Join(t.TempDir(), "nope")) != "" {
		t.Error("ResolveDir of a missing dir")
	}
}

func TestSearchRanking(t *testing.T) {
	ix, err := Load(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{
		"make slides":            "pptx-deck",
		"seo audit":              "seo-audit",
		"write a cover letter":   "cover-letter",
		"monthly budget":         "budget",
		"a presentation for me":  "pptx-deck",
		"blog articles":          "blog-post",
		"job application letter": "cover-letter",
	} {
		hits := ix.Search(q, 8)
		if len(hits) == 0 || hits[0].Skill.Name != want {
			var got []string
			for _, h := range hits {
				got = append(got, h.Skill.Name)
			}
			t.Errorf("%q -> %v, want first %s", q, got, want)
		}
	}
	if len(ix.Search("zzzz qqqq", 8)) != 0 {
		t.Error("nonsense should match nothing")
	}
	if len(ix.Search("seo audit blog budget letter slides", 3)) != 3 {
		t.Error("limit not applied")
	}
}

// TestSearchRealLibrary runs the three headline queries against the shipped skills.
func TestSearchRealLibrary(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "agent", "overlay", "skills")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("skill library not present")
	}
	ix, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ix.Len() < 100 {
		t.Fatalf("only %d skills indexed", ix.Len())
	}
	t.Logf("indexed %d skills, skipped %d", ix.Len(), ix.Skipped())
	for q, words := range map[string][]string{
		"make slides":          {"slide", "pptx", "presentation", "deck", "powerpoint"},
		"seo audit":            {"seo"},
		"write a cover letter": {"cover", "resume", "job", "career"},
	} {
		hits := ix.Search(q, 8)
		if len(hits) == 0 {
			t.Errorf("%q: no hits", q)
			continue
		}
		top := strings.ToLower(hits[0].Skill.Name + " " + hits[0].Skill.Description)
		ok := false
		for _, w := range words {
			if strings.Contains(top, w) {
				ok = true
			}
		}
		if !ok {
			t.Errorf("%q: top hit %s is not relevant", q, hits[0].Skill.Name)
		}
		t.Logf("%q -> %s", q, hits[0].Skill.Name)
	}
}

func tool(t *testing.T, ix *Index, name string) func(args string) (string, error) {
	t.Helper()
	for _, tl := range ix.Tools() {
		if tl.Name == name {
			if !json.Valid(tl.Params) {
				t.Fatalf("%s params invalid", name)
			}
			return func(a string) (string, error) { return tl.Run(context.Background(), json.RawMessage(a)) }
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}

func TestToolsFindLoadRead(t *testing.T) {
	root := fixture(t)
	write(t, root, "seo/seo-audit/big.txt", strings.Repeat("a", MaxFileBytes+500))
	write(t, root, "writing/cover-letter/SKILL.md", skill("cover-letter", "Write a tailored cover letter.", "cover letter", strings.Repeat("line of text\n", 3000)))
	ix, _ := Load(root)

	find := tool(t, ix, "find_skills")
	out, err := find(`{"query":"seo audit"}`)
	if err != nil || !strings.Contains(out, "- seo-audit: Audit a website") {
		t.Errorf("find: %q %v", out, err)
	}
	if _, err := find(`{"query":"  "}`); err == nil {
		t.Error("blank query accepted")
	}
	if !strings.Contains(ix.Tools()[0].Description, "cannot run here") {
		t.Error("find_skills description lacks the guidance")
	}

	load := tool(t, ix, "load_skill")
	out, err = load(`{"name":"seo-audit"}`)
	if err != nil || !strings.Contains(out, "# SEO audit") || strings.Contains(out, "description:") ||
		!strings.Contains(out, "- references/checklist.md") || !strings.Contains(out, "- scripts/crawl.py") {
		t.Errorf("load: %q %v", out, err)
	}
	out, _ = load(`{"name":"cover-letter"}`)
	if !strings.Contains(out, "[truncated:") || len(out) > MaxBody+400 {
		t.Errorf("long body not truncated (len %d)", len(out))
	}
	if _, err := load(`{"name":"nope"}`); err == nil {
		t.Error("unknown skill")
	}

	read := tool(t, ix, "read_skill_file")
	out, err = read(`{"name":"seo-audit","path":"references/checklist.md"}`)
	if err != nil || out != "- titles\n- meta\n" {
		t.Errorf("read: %q %v", out, err)
	}
	out, err = read(`{"name":"seo-audit","path":"big.txt"}`)
	if err != nil || !strings.Contains(out, "[truncated:") || len(out) > MaxFileBytes+200 {
		t.Errorf("big read: len %d err %v", len(out), err)
	}
	if _, err := read(`{"name":"seo-audit","path":"assets/logo.png"}`); err == nil {
		t.Error("binary ext read")
	}
	write(t, root, "seo/seo-audit/assets/data.dat", "ab\x00cd")
	if _, err := read(`{"name":"seo-audit","path":"assets/data.dat"}`); err == nil {
		t.Error("NUL content read")
	}
}

func TestReadTraversalRejected(t *testing.T) {
	root := fixture(t)
	write(t, root, "secret.txt", "top secret")
	write(t, root, "seo/other.txt", "sibling")
	ix, _ := Load(root)
	read := tool(t, ix, "read_skill_file")
	abs := filepath.Join(root, "secret.txt")
	for _, p := range []string{
		"../../secret.txt", "../seo-audit/../../secret.txt", "references/../../../secret.txt", "..", ".", "",
		"/etc/passwd", abs, `..\..\secret.txt`, "references/../../other.txt", "a\x00b", "C:/Windows/win.ini",
	} {
		args, _ := json.Marshal(map[string]string{"name": "seo-audit", "path": p})
		if out, err := read(string(args)); err == nil {
			t.Errorf("path %q accepted: %q", p, out)
		}
	}
	// A symlink out of the skill folder must not be followed (skipped where symlinks are unavailable).
	link := filepath.Join(root, "seo", "seo-audit", "leak.txt")
	if err := os.Symlink(abs, link); err == nil {
		if out, err := read(`{"name":"seo-audit","path":"leak.txt"}`); err == nil {
			t.Errorf("symlink escape read: %q", out)
		}
	}
}
