package skills

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHintsFixture(t *testing.T) {
	ix, err := Load(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	h := ix.Hints("make a powerpoint deck about our roadmap", 5)
	if !strings.HasPrefix(h, "- pptx-deck: ") || !strings.HasSuffix(h, "\n") {
		t.Errorf("hints = %q", h)
	}
	if h := ix.Hints("what's the weather like today", 5); h != "" {
		t.Errorf("unrelated query gave hints %q", h)
	}
	if h := ix.Hints("", 5); h != "" {
		t.Errorf("empty query gave %q", h)
	}
	if h := ix.Hints("seo audit", 0); h != "" {
		t.Errorf("n=0 gave %q", h)
	}
	var nilIx *Index
	if nilIx.Hints("seo", 3) != "" {
		t.Error("nil index must give no hints")
	}
	if got := strings.Count(ix.Hints("seo audit blog budget cover letter slides", 2), "\n"); got > 2 {
		t.Errorf("limit not applied: %d lines", got)
	}
}

func TestWebIntent(t *testing.T) {
	for q, want := range map[string][2]bool{
		"build a landing page for my app":   {true, true},
		"make me a website":                 {true, false},
		"a simple web page with a form":     {true, false},
		"write an HTML file":                {true, false},
		"design the UI for settings":        {true, false},
		"summarise this pdf":                {false, false},
		"we are landing in paris next week": {false, false},
	} {
		w, l := webIntent(q)
		if w != want[0] || l != want[1] {
			t.Errorf("%q: web=%v landing=%v, want %v", q, w, l, want)
		}
	}
}

func TestHintsRealLibrary(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "agent", "overlay", "skills")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("skill library not present")
	}
	ix, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := ix.Hints("write me a quick website landing page for my lord jagannath", 5)
	t.Logf("hints:\n%s", h)
	for _, want := range []string{"- landing-page-copy:", "- frontend-design:"} {
		if !strings.Contains(h, want) {
			t.Errorf("hints missing %s:\n%s", want, h)
		}
	}
	if n := strings.Count(h, "\n"); n > 5 {
		t.Errorf("%d hints, want at most 5", n)
	}
	for _, q := range []string{"make slides for my talk", "build a budget spreadsheet"} {
		t.Logf("%q:\n%s", q, ix.Hints(q, 5))
	}
}

func TestCommunityTagsFileMerged(t *testing.T) {
	ix, err := Load(filepath.Join("..", "..", "..", "agent", "overlay", "skills"))
	if err != nil || ix.Len() == 0 {
		t.Skip("skill library not available")
	}
	s, ok := ix.Get("pptx")
	if !ok {
		t.Skip("pptx skill not present")
	}
	if !slices.Contains(s.Tags, "slides") {
		t.Fatalf("pptx tags missing TAGS.yaml entries: %v", s.Tags)
	}
	h := ix.Hints("make me a website for my bakery", 5)
	if !strings.Contains(h, "single-file-web-page") {
		t.Fatalf("web hints missing single-file-web-page:\n%s", h)
	}
}
