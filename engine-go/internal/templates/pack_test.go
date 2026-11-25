package templates

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func inlineBot(name string) *Manifest {
	m := base()
	m.Name = name
	m.Routines = []Routine{{Name: "Check", Prompt: "Look around.", Cron: "0 9 * * *", When: "Every day at 9:00"}}
	return &m
}

func TestParsePackValid(t *testing.T) {
	p, err := ParsePack([]byte(`{
		"format":"synus.pack/v1","slug":"My-Pack","name":"  My   pack ","description":"d",
		"folders":[{"name":"Work"},{"name":" Home "}],
		"bots":[{"folder":"work","template":"Daily-Brief"},{"folder":"Home","bot":{"format":"synus.bot/v1","name":"Helper","instructions":"Help."}},{"bot":{"format":"synus.bot/v1","name":"Loose","instructions":"Help."}}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Slug != "my-pack" || p.Name != "My pack" || p.Folders[1].Name != "Home" {
		t.Fatalf("not normalised: %+v", p)
	}
	if p.Bots[0].Folder != "Work" || p.Bots[0].Template != "daily-brief" || p.Bots[2].Folder != "" {
		t.Fatalf("bots %+v", p.Bots)
	}
	if p.Bots[1].Bot.Look.Shape != "orb" || p.Bots[1].Bot.Routines == nil {
		t.Fatalf("inline bot not normalised: %+v", p.Bots[1].Bot)
	}
}

func TestParsePackInvalid(t *testing.T) {
	bot := `{"format":"synus.bot/v1","name":"B","instructions":"Help."}`
	cases := map[string]string{
		"not json":         `nope`,
		"wrong format":     `{"format":"synus.bot/v1","name":"x","bots":[{"bot":` + bot + `}]}`,
		"no name":          `{"format":"synus.pack/v1","bots":[{"bot":` + bot + `}]}`,
		"no bots":          `{"format":"synus.pack/v1","name":"x","bots":[]}`,
		"both kinds":       `{"format":"synus.pack/v1","name":"x","bots":[{"template":"daily-brief","bot":` + bot + `}]}`,
		"neither kind":     `{"format":"synus.pack/v1","name":"x","bots":[{"folder":""}]}`,
		"unknown starter":  `{"format":"synus.pack/v1","name":"x","bots":[{"template":"no-such-starter"}]}`,
		"unknown folder":   `{"format":"synus.pack/v1","name":"x","folders":[{"name":"A"}],"bots":[{"folder":"B","bot":` + bot + `}]}`,
		"duplicate folder": `{"format":"synus.pack/v1","name":"x","folders":[{"name":"A"},{"name":"a"}],"bots":[{"bot":` + bot + `}]}`,
		"empty folder":     `{"format":"synus.pack/v1","name":"x","folders":[{"name":" "}],"bots":[{"bot":` + bot + `}]}`,
		"bad inline bot":   `{"format":"synus.pack/v1","name":"x","bots":[{"bot":{"format":"synus.bot/v1","name":"B","instructions":""}}]}`,
		"bad slug":         `{"format":"synus.pack/v1","slug":"No Good","name":"x","bots":[{"bot":` + bot + `}]}`,
		"long name":        `{"format":"synus.pack/v1","name":"` + strings.Repeat("a", 41) + `","bots":[{"bot":` + bot + `}]}`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParsePack([]byte(in)); !errors.Is(err, ErrInvalid) && err == nil {
				t.Fatalf("accepted %s", in)
			}
		})
	}
	t.Run("too many bots", func(t *testing.T) {
		var parts []string
		for i := 0; i <= MaxPackBots; i++ {
			parts = append(parts, `{"bot":`+bot+`}`)
		}
		if _, err := ParsePack([]byte(`{"format":"synus.pack/v1","name":"x","bots":[` + strings.Join(parts, ",") + `]}`)); err == nil {
			t.Fatal("accepted too many bots")
		}
	})
	t.Run("too many folders", func(t *testing.T) {
		var parts []string
		for i := 0; i <= MaxPackFolders; i++ {
			parts = append(parts, `{"name":"F`+string(rune('a'+i))+`"}`)
		}
		if _, err := ParsePack([]byte(`{"format":"synus.pack/v1","name":"x","folders":[` + strings.Join(parts, ",") + `],"bots":[{"bot":` + bot + `}]}`)); err == nil {
			t.Fatal("accepted too many folders")
		}
	})
	t.Run("too large", func(t *testing.T) {
		if _, err := ParsePack(bytes.Repeat([]byte(" "), MaxPackFileBytes+1)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestPackResolve(t *testing.T) {
	p, err := ParsePack([]byte(`{"format":"synus.pack/v1","name":"x","bots":[{"template":"daily-brief"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	r, err := p.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if r.Bots[0].Bot == nil || r.Bots[0].Bot.Slug != "daily-brief" || r.Bots[0].Template != "daily-brief" {
		t.Fatalf("resolved = %+v", r.Bots[0])
	}
	if p.Bots[0].Bot != nil {
		t.Fatal("Resolve changed the source pack")
	}
}

func TestPackJSONRoundTrip(t *testing.T) {
	p := Pack{Format: PackFormat, Name: "RT", Folders: []PackFolder{{Name: "A"}}, Bots: []PackBot{{Folder: "A", Bot: inlineBot("One")}, {Template: "daily-brief"}}}
	if err := p.Normalize(); err != nil {
		t.Fatal(err)
	}
	q, err := ParsePack(p.JSON())
	if err != nil || q.Name != "RT" || len(q.Bots) != 2 || q.Bots[0].Bot.Name != "One" {
		t.Fatalf("round trip: %+v %v", q, err)
	}
}

// ---- gallery ----

const repoPacks = "../../../bot-packs"

func TestPackGalleryInSync(t *testing.T) {
	src, err := filepath.Glob(filepath.Join(repoPacks, "*.json"))
	if err != nil || len(src) == 0 {
		t.Skipf("repo packs not found (%v)", err)
	}
	emb, _ := packFS.ReadDir("packgallery")
	if len(emb) != len(src) {
		t.Fatalf("embedded packs: %d files, bot-packs has %d; run go generate ./internal/templates", len(emb), len(src))
	}
	for _, p := range src {
		want, _ := os.ReadFile(p)
		got, err := packFS.ReadFile("packgallery/" + filepath.Base(p))
		if err != nil || !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
			t.Errorf("%s differs from the embedded copy; run go generate ./internal/templates", filepath.Base(p))
		}
	}
}

func TestPackGalleryValid(t *testing.T) {
	list, err := PackGallery()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 2 {
		t.Fatalf("pack gallery has %d packs, want at least 2", len(list))
	}
	have := map[string]Pack{}
	for _, p := range list {
		have[p.Slug] = p
		t.Run(p.Slug, func(t *testing.T) {
			if p.Description == "" || len(p.Folders) == 0 || p.Author == "" {
				t.Errorf("needs a description, an author and folders")
			}
			for i, b := range p.Bots {
				if b.Bot == nil || b.Folder == "" {
					t.Errorf("bots[%d] unresolved or without a folder", i)
					continue
				}
				c := b.Bot.clone()
				if fs := Scan(&c, ScanOptions{}); len(fs) != 0 {
					t.Errorf("bots[%d]: scanner findings in a starter pack: %+v", i, fs)
				}
			}
		})
	}
	for _, slug := range []string{"founder-ops", "ops-bot"} {
		if _, ok := have[slug]; !ok {
			t.Errorf("missing pack %s", slug)
		}
	}
	ops := have["ops-bot"]
	found := false
	for _, b := range ops.Bots {
		if b.Template == "ops-bot" {
			found = true
		}
	}
	if !found {
		t.Error("the ops-bot pack must hold the ops-bot template")
	}
	if _, ok := GalleryPack("FOUNDER-OPS"); !ok {
		t.Error("GalleryPack is case sensitive")
	}
	src, ok := GalleryPackSource("founder-ops")
	if !ok || src.Bots[0].Bot != nil || src.Bots[0].Template == "" {
		t.Errorf("GalleryPackSource must keep references: %+v", src.Bots)
	}
}

func TestOpsBotStarter(t *testing.T) {
	m, ok := GalleryTemplate("ops-bot")
	if !ok {
		t.Fatal("no ops-bot starter")
	}
	if m.Category != "Ops" || len(m.Routines) < 3 {
		t.Fatalf("ops-bot: category %q, %d routines", m.Category, len(m.Routines))
	}
	for _, r := range m.Routines {
		if !r.Quiet {
			t.Errorf("routine %q must be quiet (posts only when something needs attention)", r.Name)
		}
	}
}

// ---- review / install against a fake bot store ----

type fakeBots struct {
	contracts.BotStore // unused methods panic
	bots               []contracts.Bot
	folders            []contracts.BotFolder
	failCreateAfter    int // CreateBot fails once this many bots exist (0 = never)
}

func (f *fakeBots) ListBotFolders(_ context.Context, _ string) ([]contracts.BotFolder, error) {
	return append([]contracts.BotFolder{}, f.folders...), nil
}
func (f *fakeBots) SaveBotFolder(_ context.Context, x contracts.BotFolder) (contracts.BotFolder, error) {
	x.ID = "f" + string(rune('0'+len(f.folders)))
	f.folders = append(f.folders, x)
	return x, nil
}
func (f *fakeBots) CreateBot(_ context.Context, b contracts.Bot) (contracts.Bot, error) {
	if f.failCreateAfter > 0 && len(f.bots) >= f.failCreateAfter {
		return contracts.Bot{}, errors.New("disk full")
	}
	b.ID = "b" + string(rune('0'+len(f.bots)))
	f.bots = append(f.bots, b)
	return b, nil
}

type fakeTpl struct {
	contracts.TemplateStore
	installs []contracts.TemplateInstall
}

func (f *fakeTpl) AddTemplateInstall(_ context.Context, in contracts.TemplateInstall) (contracts.TemplateInstall, error) {
	in.ID = "i"
	f.installs = append(f.installs, in)
	return in, nil
}

type fakeRoutines struct{ created int }

func (f *fakeRoutines) BotRoutines(_ context.Context, _, _ string) ([]Routine, error) {
	return nil, nil
}
func (f *fakeRoutines) CreateDisabled(_ context.Context, _, _ string, _ Routine) (string, error) {
	f.created++
	return "r", nil
}

func TestInstallPackFake(t *testing.T) {
	bots, tpl, rt := &fakeBots{folders: []contracts.BotFolder{{ID: "old", Name: "work"}}}, &fakeTpl{}, &fakeRoutines{}
	svc := &Service{Bots: bots, Templates: tpl, Routines: rt}
	p := Pack{Format: PackFormat, Name: "P", Folders: []PackFolder{{Name: "Work"}, {Name: "Home"}},
		Bots: []PackBot{{Folder: "Work", Bot: inlineBot("A")}, {Folder: "Home", Bot: inlineBot("B")}, {Template: "daily-brief"}}}

	rv, err := svc.ReviewPack(ctx(), "u", p, contracts.TemplateSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(bots.bots) != 0 || len(bots.folders) != 1 || rt.created != 0 {
		t.Fatal("review created something")
	}
	if !rv.Folders[0].Exists || rv.Folders[1].Exists || len(rv.Bots) != 3 || rv.Routines != 2+len(mustTpl(t, "daily-brief").Routines) {
		t.Fatalf("review = %+v", rv)
	}

	res, err := svc.InstallPack(ctx(), "u", p, contracts.TemplateSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(bots.folders) != 2 || res.Folders[0].Created || res.Folders[0].ID != "old" || !res.Folders[1].Created {
		t.Fatalf("folders %+v / %+v", res.Folders, bots.folders)
	}
	if bots.bots[0].FolderID != "old" || bots.bots[1].FolderID != res.Folders[1].ID || bots.bots[2].FolderID != "" {
		t.Fatalf("placement: %+v", bots.bots)
	}
	if len(tpl.installs) != 3 || tpl.installs[2].Source != contracts.TemplateSourceGallery || tpl.installs[2].Ref != "daily-brief" {
		t.Fatalf("installs %+v", tpl.installs)
	}
	for _, b := range res.Bots {
		for _, r := range b.Routines {
			if r.Enabled || !r.Created {
				t.Fatalf("routine %+v must be created disabled", r)
			}
		}
	}
	if rt.created != rv.Routines {
		t.Fatalf("created %d routines, review said %d", rt.created, rv.Routines)
	}
}

func TestInstallPackStripsSecrets(t *testing.T) {
	bots := &fakeBots{}
	svc := &Service{Bots: bots, Templates: &fakeTpl{}}
	m := inlineBot("Leaky")
	m.Instructions = "Do the work. Token ghp_0123456789abcdefghijABCDEFGHIJ012345 is for deploys."
	m.Routines[0].Prompt = "Post to https://hooks.slack.com/services/T0/B0/abcdef"
	p := Pack{Format: PackFormat, Name: "P", Bots: []PackBot{{Bot: m}}}
	rv, err := svc.ReviewPack(ctx(), "u", p, contracts.TemplateSourceFile)
	if err != nil || len(rv.Stripped) == 0 || len(rv.Warnings) == 0 {
		t.Fatalf("review %+v %v", rv, err)
	}
	if _, err := svc.InstallPack(ctx(), "u", p, contracts.TemplateSourceFile); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(bots.bots[0].Instructions, "ghp_") {
		t.Fatalf("secret was installed: %q", bots.bots[0].Instructions)
	}
}

func TestInstallPackInvalidCreatesNothing(t *testing.T) {
	bots := &fakeBots{}
	svc := &Service{Bots: bots, Templates: &fakeTpl{}}
	bad := inlineBot("Bad")
	bad.Routines[0].Cron = "nope"
	_, err := svc.InstallPack(ctx(), "u", Pack{Format: PackFormat, Name: "P", Folders: []PackFolder{{Name: "F"}}, Bots: []PackBot{{Bot: inlineBot("Ok")}, {Bot: bad}}}, contracts.TemplateSourceFile)
	if !errors.Is(err, ErrInvalid) || len(bots.bots) != 0 || len(bots.folders) != 0 {
		t.Fatalf("err %v, bots %d, folders %d", err, len(bots.bots), len(bots.folders))
	}
}

func TestInstallPackPartialFailure(t *testing.T) {
	bots := &fakeBots{failCreateAfter: 2}
	svc := &Service{Bots: bots, Templates: &fakeTpl{}}
	p := Pack{Format: PackFormat, Name: "P", Folders: []PackFolder{{Name: "F"}}, Bots: []PackBot{
		{Folder: "F", Bot: inlineBot("One")}, {Folder: "F", Bot: inlineBot("Two")}, {Folder: "F", Bot: inlineBot("Three")}}}
	res, err := svc.InstallPack(ctx(), "u", p, contracts.TemplateSourceFile)
	var pe *PackInstallError
	if !errors.As(err, &pe) || pe.Index != 2 || pe.Name != "Three" {
		t.Fatalf("err = %v", err)
	}
	if len(res.Bots) != 2 || len(res.Folders) != 1 || res.Bots[1].Bot.Name != "Two" {
		t.Fatalf("result must list the bots that were created: %+v", res)
	}
}

func mustTpl(t *testing.T, slug string) Manifest {
	t.Helper()
	m, ok := GalleryTemplate(slug)
	if !ok {
		t.Fatalf("no starter %s", slug)
	}
	return m
}

func ctx() context.Context { return context.Background() }
