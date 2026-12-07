package templates

import (
	"strings"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/skills"
)

const repoGallery = "../../../bot-templates"

// The embedded copy must match bot-templates/ at the repo root
// (go generate ./internal/templates refreshes it).
func TestGalleryInSync(t *testing.T) {
	src, err := filepath.Glob(filepath.Join(repoGallery, "*.json"))
	if err != nil || len(src) == 0 {
		t.Skipf("repo gallery not found (%v)", err)
	}
	emb, _ := galleryFS.ReadDir("gallery")
	if len(emb) != len(src) {
		t.Fatalf("embedded gallery has %d files, bot-templates has %d; run go generate ./internal/templates", len(emb), len(src))
	}
	for _, p := range src {
		want, _ := os.ReadFile(p)
		got, err := galleryFS.ReadFile("gallery/" + filepath.Base(p))
		if err != nil || !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
			t.Errorf("%s differs from the embedded copy; run go generate ./internal/templates", filepath.Base(p))
		}
	}
}

func TestGalleryValid(t *testing.T) {
	list, err := Gallery()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 16 {
		t.Fatalf("gallery has %d templates, want at least 16", len(list))
	}
	dir := "../../../agent/overlay/skills"
	ix, err := skills.Load(dir)
	if err != nil || ix.Len() == 0 {
		t.Fatalf("skills index: %v (len %d)", err, ix.Len())
	}
	cat := map[string]bool{}
	for _, e := range connectors.EmbeddedCatalog() {
		cat[e.ID] = true
	}
	if len(cat) == 0 {
		t.Fatal("empty connector catalog")
	}
	for _, m := range list {
		t.Run(m.Slug, func(t *testing.T) {
			if m.Category == "" || m.Description == "" || m.Label == "" {
				t.Errorf("needs category, description and label")
			}
			if len(m.Skills) == 0 || len(m.Connectors) == 0 {
				t.Errorf("needs skills and connectors")
			}
			for _, s := range m.Skills {
				if _, ok := ix.Get(s); !ok {
					t.Errorf("unknown skill slug %q", s)
				}
			}
			for _, c := range m.Connectors {
				if !cat[c] {
					t.Errorf("unknown connector id %q", c)
				}
			}
			// A starter must pass the scanner untouched.
			c := m.clone()
			if fs := Scan(&c, ScanOptions{}); len(fs) != 0 {
				t.Errorf("scanner findings in a starter: %+v", fs)
			}
		})
	}
}

func TestBotInstructionsAddsPartAndSkills(t *testing.T) {
	m := Manifest{Instructions: "Do research.", Skills: []string{"a", "b"}}
	got := BotInstructions(m, "  Own EU.  ")
	want := "Do research.\n\nYour part of the team's work:\nOwn EU.\n\n---\nSkills to prefer: a, b"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if got := BotInstructions(m, ""); got != "Do research.\n\n---\nSkills to prefer: a, b" {
		t.Fatalf("no extra: %q", got)
	}
	long := BotInstructions(Manifest{Instructions: "x"}, strings.Repeat("y", MaxInstructions*2))
	if n := runes(long); n > MaxInstructions {
		t.Fatalf("over the cap: %d", n)
	}
	if cat := AgentCatalog(); len(cat) == 0 || cat[0].Slug == "" {
		t.Fatalf("catalog = %+v", cat)
	}
}
