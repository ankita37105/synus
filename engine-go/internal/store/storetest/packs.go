package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/templates"
)

// PacksStore is what the setup packs suite needs.
type PacksStore interface {
	contracts.Store
	contracts.BotStore
	contracts.TemplateStore
}

// recordRoutines is a templates.Routines that records what is created and can
// be told to fail on the n-th call.
type recordRoutines struct {
	mu     sync.Mutex
	made   []templates.Routine
	failAt int32 // fail the call with this 1-based number (0 = never)
	calls  atomic.Int32
}

func (r *recordRoutines) BotRoutines(context.Context, string, string) ([]templates.Routine, error) {
	return nil, nil
}

func (r *recordRoutines) CreateDisabled(_ context.Context, _, _ string, x templates.Routine) (string, error) {
	n := r.calls.Add(1)
	if r.failAt != 0 && n == r.failAt {
		return "", errors.New("routines are down")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.made = append(r.made, x)
	return fmt.Sprintf("r%d", len(r.made)), nil
}

// RunPacks runs the setup packs suite (synus.pack/v1: review, install and
// folder export) against st. Each subtest creates its own users.
func RunPacks(t *testing.T, st PacksStore) {
	var seq int
	var mu sync.Mutex
	user := func(t *testing.T) string {
		t.Helper()
		mu.Lock()
		seq++
		n := seq
		mu.Unlock()
		u, err := st.CreateUser(context.Background(), fmt.Sprintf("pack%d-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	t.Run("PackInstall", func(t *testing.T) { packInstall(t, st, user(t), user(t)) })
	t.Run("PackGalleryInstall", func(t *testing.T) { packGalleryInstall(t, st, user(t)) })
	t.Run("PackSecrets", func(t *testing.T) { packSecrets(t, st, user(t)) })
	t.Run("PackPartialFailure", func(t *testing.T) { packPartial(t, st, user(t)) })
	t.Run("PackExportFolder", func(t *testing.T) { packExport(t, st, user(t), user(t)) })
}

func packSvc(st PacksStore, rt templates.Routines) *templates.Service {
	return &templates.Service{Bots: st, Templates: st, Routines: rt}
}

func inline(name, instr string) *templates.Manifest {
	return &templates.Manifest{
		Format: contracts.TemplateFormat, Name: name, Instructions: instr,
		Routines: []templates.Routine{{Name: "Daily", Prompt: "Do the daily thing.", Cron: "0 9 * * *", When: "Every day at 9:00"}},
	}
}

func folderByName(t *testing.T, st PacksStore, user, name string) contracts.BotFolder {
	t.Helper()
	fs, err := st.ListBotFolders(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no folder %q in %+v", name, fs)
	return contracts.BotFolder{}
}

func packInstall(t *testing.T, st PacksStore, a, b string) {
	ctx := context.Background()
	rt := &recordRoutines{}
	svc := packSvc(st, rt)
	p := templates.Pack{
		Format: templates.PackFormat, Name: "Pack One",
		Folders: []templates.PackFolder{{Name: "Alpha"}, {Name: "Beta"}},
		Bots: []templates.PackBot{
			{Folder: "Alpha", Bot: inline("Pack Bot A", "You do A.")},
			{Folder: "Beta", Bot: inline("Pack Bot B", "You do B.")},
			{Bot: inline("Pack Bot C", "You do C.")},
		},
	}
	rv, err := svc.ReviewPack(ctx, a, p, contracts.TemplateSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if rv.Routines != 3 || len(rv.Bots) != 3 || rv.Folders[0].Exists {
		t.Fatalf("review %+v", rv)
	}
	if fs, _ := st.ListBotFolders(ctx, a); len(fs) != 0 {
		t.Fatalf("review created folders: %+v", fs)
	}
	if len(rt.made) != 0 {
		t.Fatal("review created routines")
	}

	res, err := svc.InstallPack(ctx, a, p, contracts.TemplateSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Bots) != 3 || len(res.Folders) != 2 || !res.Folders[0].Created {
		t.Fatalf("result %+v", res)
	}
	alpha, beta := folderByName(t, st, a, "Alpha"), folderByName(t, st, a, "Beta")
	for i, want := range []string{alpha.ID, beta.ID, ""} {
		got, err := st.GetBot(ctx, a, res.Bots[i].Bot.ID)
		if err != nil || got.FolderID != want {
			t.Fatalf("bot %d folder = %q (%v), want %q", i, got.FolderID, err, want)
		}
	}
	if len(rt.made) != 3 {
		t.Fatalf("created %d routines, want 3", len(rt.made))
	}
	for _, r := range res.Bots {
		for _, x := range r.Routines {
			if x.Enabled || !x.Created {
				t.Fatalf("routine %+v must be created disabled", x)
			}
		}
		ins, err := st.ListTemplateInstalls(ctx, a, r.Bot.ID)
		if err != nil || len(ins) != 1 || ins[0].Source != contracts.TemplateSourceFile {
			t.Fatalf("install record: %+v %v", ins, err)
		}
	}

	// Installing again reuses the folders and adds the bots again.
	res2, err := svc.InstallPack(ctx, a, p, contracts.TemplateSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Folders[0].Created || res2.Folders[0].ID != alpha.ID {
		t.Fatalf("folders must be reused: %+v", res2.Folders)
	}
	if fs, _ := st.ListBotFolders(ctx, a); len(fs) != 2 {
		t.Fatalf("folders after a second install: %+v", fs)
	}

	// Owner scoping: user b sees nothing of it.
	if fs, _ := st.ListBotFolders(ctx, b); len(fs) != 0 {
		t.Fatalf("b sees folders: %+v", fs)
	}
	if _, err := st.GetBot(ctx, b, res.Bots[0].Bot.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("b reads a's bot: %v", err)
	}
}

func packGalleryInstall(t *testing.T, st PacksStore, u string) {
	ctx := context.Background()
	rt := &recordRoutines{}
	svc := packSvc(st, rt)
	list, err := templates.PackGallery()
	if err != nil || len(list) == 0 {
		t.Fatalf("pack gallery: %v", err)
	}
	for _, g := range list {
		src, ok := templates.GalleryPackSource(g.Slug)
		if !ok {
			t.Fatalf("no source for %s", g.Slug)
		}
		res, err := svc.InstallPack(ctx, u, src, contracts.TemplateSourceGallery)
		if err != nil {
			t.Fatalf("%s: %v", g.Slug, err)
		}
		if len(res.Bots) != len(g.Bots) {
			t.Fatalf("%s: %d bots, want %d", g.Slug, len(res.Bots), len(g.Bots))
		}
		for i, rb := range res.Bots {
			ins, err := st.ListTemplateInstalls(ctx, u, rb.Bot.ID)
			if err != nil || len(ins) != 1 || ins[0].Source != contracts.TemplateSourceGallery || ins[0].Ref != g.Bots[i].Template {
				t.Fatalf("%s bot %d install record: %+v %v", g.Slug, i, ins, err)
			}
			if rb.FolderID == "" {
				t.Fatalf("%s bot %d has no folder", g.Slug, i)
			}
		}
	}
	for _, x := range rt.made {
		if x.Cron == "" {
			t.Fatalf("routine without a schedule: %+v", x)
		}
	}
}

func packSecrets(t *testing.T, st PacksStore, u string) {
	ctx := context.Background()
	svc := packSvc(st, nil)
	m := inline("Leaky Pack Bot", "Do the work. The key is ghp_0123456789abcdefghijABCDEFGHIJ012345 for deploys.")
	m.Memories = []templates.Memory{{Kind: "fact", Text: "Mail ceo@example.com for approvals."}}
	p := templates.Pack{Format: templates.PackFormat, Name: "Leaky", Bots: []templates.PackBot{{Bot: m}}}
	rv, err := svc.ReviewPack(ctx, u, p, contracts.TemplateSourceFile)
	if err != nil || len(rv.Stripped) < 2 {
		t.Fatalf("review stripped %+v (%v)", rv.Stripped, err)
	}
	res, err := svc.InstallPack(ctx, u, p, contracts.TemplateSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetBot(ctx, u, res.Bots[0].Bot.ID)
	if err != nil || strings.Contains(got.Instructions, "ghp_") {
		t.Fatalf("secret reached the store: %q (%v)", got.Instructions, err)
	}
	// Untrusted text stays data: instructions are stored as written, not run.
	if !strings.Contains(got.Instructions, "Do the work.") {
		t.Fatalf("instructions: %q", got.Instructions)
	}
}

func packPartial(t *testing.T, st PacksStore, u string) {
	ctx := context.Background()
	rt := &recordRoutines{failAt: 2} // the second bot's routine fails
	svc := packSvc(st, rt)
	p := templates.Pack{Format: templates.PackFormat, Name: "Partial", Folders: []templates.PackFolder{{Name: "Part"}}, Bots: []templates.PackBot{
		{Folder: "Part", Bot: inline("Part One", "One.")},
		{Folder: "Part", Bot: inline("Part Two", "Two.")},
		{Folder: "Part", Bot: inline("Part Three", "Three.")},
	}}
	res, err := svc.InstallPack(ctx, u, p, contracts.TemplateSourceFile)
	var pe *templates.PackInstallError
	if !errors.As(err, &pe) || pe.Index != 1 || pe.Name != "Part Two" {
		t.Fatalf("err = %v", err)
	}
	if len(res.Bots) != 2 || len(res.Folders) != 1 {
		t.Fatalf("result must list what exists: %+v", res)
	}
	bots, err := st.ListBots(ctx, u, true)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, b := range bots {
		names[b.Name] = true
	}
	if !names["Part One"] || !names["Part Two"] || names["Part Three"] {
		t.Fatalf("bots after a failed install: %v", names)
	}
}

func packExport(t *testing.T, st PacksStore, a, b string) {
	ctx := context.Background()
	svc := packSvc(st, nil)
	f, err := st.SaveBotFolder(ctx, contracts.BotFolder{UserID: a, Name: "Exports"})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name, instr, folder string) contracts.Bot {
		x, err := st.CreateBot(ctx, contracts.Bot{UserID: a, Name: name, Instructions: instr, FolderID: folder})
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	mk("Export One", "You do the first thing.", f.ID)
	mk("Export Two", "You do the second thing.", f.ID)
	mk("Elsewhere", "Not in the folder.", "")

	p, _, err := svc.ExportFolder(ctx, a, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != templates.PackFormat || p.Name != "Exports" || len(p.Bots) != 2 || p.Bots[0].Folder != "Exports" {
		t.Fatalf("pack %+v", p)
	}
	// The export is itself a valid pack that installs for another user.
	q, err := templates.ParsePack(p.JSON())
	if err != nil {
		t.Fatalf("exported pack does not parse: %v", err)
	}
	res, err := packSvc(st, nil).InstallPack(ctx, b, q, contracts.TemplateSourceFile)
	if err != nil || len(res.Bots) != 2 {
		t.Fatalf("install of the export: %v %+v", err, res)
	}

	// Another user's folder is not found; an empty folder has nothing to export.
	if _, _, err := svc.ExportFolder(ctx, b, f.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("foreign folder: %v", err)
	}
	empty, _ := st.SaveBotFolder(ctx, contracts.BotFolder{UserID: a, Name: "Empty"})
	if _, _, err := svc.ExportFolder(ctx, a, empty.ID); !errors.Is(err, templates.ErrInvalid) {
		t.Fatalf("empty folder: %v", err)
	}

	// A hard secret in any bot refuses the whole export.
	mk("Export Leak", "Use the token ghp_0123456789abcdefghijABCDEFGHIJ012345 to deploy.", f.ID)
	var se *templates.SecretError
	if _, _, err := svc.ExportFolder(ctx, a, f.ID); !errors.As(err, &se) {
		t.Fatalf("secret export: %v", err)
	}
}
