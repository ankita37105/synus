package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// BotsStore is what the bots suite needs: the full store plus BotStore.
type BotsStore interface {
	contracts.Store
	contracts.BotStore
}

// RunBots runs the Phase 1 bots suite (bots, folders, the default bot and its
// agent-profile compat view, and the new bot fields on threads, messages and
// tasks) against st. Each subtest creates its own users.
func RunBots(t *testing.T, st BotsStore) {
	var seq int
	var mu sync.Mutex
	user := func(t *testing.T) string {
		t.Helper()
		mu.Lock()
		seq++
		n := seq
		mu.Unlock()
		u, err := st.CreateUser(context.Background(), fmt.Sprintf("b%d-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	t.Run("BotsCRUD", func(t *testing.T) { botsCRUD(t, st, user(t), user(t)) })
	t.Run("HandleDedupe", func(t *testing.T) { botHandles(t, st, user(t), user(t)) })
	t.Run("HandleRace", func(t *testing.T) { botHandleRace(t, st, user(t)) })
	t.Run("ArchiveAndOrder", func(t *testing.T) { botArchive(t, st, user(t)) })
	t.Run("DefaultBot", func(t *testing.T) { defaultBot(t, st, user(t), user(t), user(t)) })
	t.Run("DefaultBotRace", func(t *testing.T) { defaultBotRace(t, st, user(t)) })
	t.Run("AgentProfileShim", func(t *testing.T) { agentProfileShim(t, st, user(t)) })
	t.Run("Folders", func(t *testing.T) { botFolders(t, st, user(t), user(t)) })
	t.Run("BotFields", func(t *testing.T) { botFields(t, st, user(t)) })
	t.Run("ThreadSetters", func(t *testing.T) { threadSetters(t, st, user(t), user(t)) })
}

func mustBot(t *testing.T, st BotsStore, b contracts.Bot) contracts.Bot {
	t.Helper()
	out, err := st.CreateBot(context.Background(), b)
	if err != nil {
		t.Fatalf("CreateBot(%q): %v", b.Name, err)
	}
	return out
}

func botsCRUD(t *testing.T, st BotsStore, a, b string) {
	ctx := context.Background()
	if l, err := st.ListBots(ctx, a, true); err != nil || len(l) != 0 {
		t.Fatalf("fresh user bots = %+v %v", l, err)
	}
	first := mustBot(t, st, contracts.Bot{UserID: a, Name: "Chief of Staff"})
	if first.ID == "" || first.UserID != a || first.Handle != "chief-of-staff" || !first.IsDefault ||
		first.MemoryPolicy != contracts.MemorySharedPrivate || first.Avatar.Shape != "orb" || first.Avatar.Color != 1 ||
		first.CreatedAt.IsZero() || first.UpdatedAt.IsZero() || first.ArchivedAt != nil {
		t.Fatalf("first bot = %+v", first)
	}
	second := mustBot(t, st, contracts.Bot{UserID: a, Name: "Writer", Label: "Copy",
		Avatar: contracts.BotAvatar{Shape: "spark", Color: 5}, MemoryPolicy: contracts.MemoryPrivate})
	if second.IsDefault || second.Handle != "writer" || second.Avatar.Shape != "spark" || second.Avatar.Color != 5 ||
		second.MemoryPolicy != contracts.MemoryPrivate {
		t.Fatalf("second bot = %+v", second)
	}
	got, err := st.GetBot(ctx, a, second.ID)
	if err != nil || got.ID != second.ID || got.Label != "Copy" || got.Handle != "writer" {
		t.Fatalf("GetBot = %+v %v", got, err)
	}
	if _, err := st.GetBot(ctx, b, second.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B read A's bot: %v", err)
	}
	if _, err := st.GetBot(ctx, a, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("unknown bot: %v", err)
	}

	// Patch every field; the handle never follows a rename.
	name, label, instr := "Ghostwriter", "Words", "Write crisp copy."
	folder, model, secret, pool, node := "f1", "gpt-x", "sec-1", "pool-1", "cloud"
	pinned, hidden, notify, sort := true, true, true, 7
	mem, dm := contracts.MemoryPrivate, "thread-dm"
	av := contracts.BotAvatar{Shape: "hex", Color: 9}
	if _, err := st.UpdateBot(ctx, b, second.ID, contracts.BotPatch{Name: &name}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B updated A's bot: %v", err)
	}
	up, err := st.UpdateBot(ctx, a, second.ID, contracts.BotPatch{
		Name: &name, Label: &label, Instructions: &instr, Avatar: &av, FolderID: &folder,
		Pinned: &pinned, Hidden: &hidden, Sort: &sort, Model: &model, ModelSecret: &secret,
		PoolID: &pool, NodeID: &node, Notify: &notify, MemoryPolicy: &mem, DMThreadID: &dm,
	})
	if err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}
	re, _ := st.GetBot(ctx, a, second.ID)
	for _, g := range []contracts.Bot{up, re} {
		if g.Name != name || g.Handle != "writer" || g.Label != label || g.Instructions != instr ||
			g.Avatar.Shape != "hex" || g.Avatar.Color != 9 || g.FolderID != folder || !g.Pinned || !g.Hidden ||
			g.Sort != sort || g.Model != model || g.ModelSecret != secret || g.PoolID != pool || g.NodeID != node ||
			!g.Notify || g.MemoryPolicy != mem || g.DMThreadID != dm || g.IsDefault {
			t.Fatalf("updated bot = %+v", g)
		}
	}
	// An empty patch is a no-op that returns the bot.
	if same, err := st.UpdateBot(ctx, a, second.ID, contracts.BotPatch{}); err != nil || same.Name != name {
		t.Fatalf("empty patch = %+v %v", same, err)
	}
	if _, err := st.UpdateBot(ctx, a, "nope", contracts.BotPatch{Name: &name}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("update unknown bot: %v", err)
	}
	if lb, _ := st.ListBots(ctx, b, true); len(lb) != 0 {
		t.Fatalf("B sees %d bots", len(lb))
	}
}

func botHandles(t *testing.T, st BotsStore, a, b string) {
	want := []string{"chief-of-staff", "chief-of-staff-2", "chief-of-staff-3"}
	for _, h := range want {
		if got := mustBot(t, st, contracts.Bot{UserID: a, Name: "Chief of Staff!"}); got.Handle != h {
			t.Fatalf("handle = %q, want %q", got.Handle, h)
		}
	}
	// Handles are per user.
	if got := mustBot(t, st, contracts.Bot{UserID: b, Name: "Chief  of   Staff"}); got.Handle != "chief-of-staff" {
		t.Fatalf("B handle = %q", got.Handle)
	}
	if got := mustBot(t, st, contracts.Bot{UserID: a, Name: "  ***  "}); got.Handle != "synus" {
		t.Fatalf("empty-slug handle = %q, want synus", got.Handle)
	}
	if got := mustBot(t, st, contracts.Bot{UserID: a, Name: "Anything", Handle: "Research Desk"}); got.Handle != "research-desk" {
		t.Fatalf("explicit handle = %q", got.Handle)
	}
	// A rename keeps the handle, so the old slug stays taken.
	bots, _ := st.ListBots(context.Background(), a, true)
	nn := "Somebody Else"
	if _, err := st.UpdateBot(context.Background(), a, bots[0].ID, contracts.BotPatch{Name: &nn}); err != nil {
		t.Fatal(err)
	}
	if got := mustBot(t, st, contracts.Bot{UserID: a, Name: "Chief of Staff"}); got.Handle != "chief-of-staff-4" {
		t.Fatalf("after rename handle = %q, want chief-of-staff-4", got.Handle)
	}
}

func botHandleRace(t *testing.T, st BotsStore, a string) {
	const n = 8
	var wg sync.WaitGroup
	out := make([]contracts.Bot, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out[i], errs[i] = st.CreateBot(context.Background(), contracts.Bot{UserID: a, Name: "Twin"})
		}(i)
	}
	wg.Wait()
	seen, defaults := map[string]bool{}, 0
	for i := range out {
		if errs[i] != nil {
			t.Fatalf("CreateBot #%d: %v", i, errs[i])
		}
		if seen[out[i].Handle] {
			t.Fatalf("duplicate handle %q", out[i].Handle)
		}
		seen[out[i].Handle] = true
		if out[i].IsDefault {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("%d default bots, want 1", defaults)
	}
}

func botArchive(t *testing.T, st BotsStore, a string) {
	ctx := context.Background()
	z := mustBot(t, st, contracts.Bot{UserID: a, Name: "Zed", Sort: 2})
	y := mustBot(t, st, contracts.Bot{UserID: a, Name: "Yan", Sort: 1})
	x := mustBot(t, st, contracts.Bot{UserID: a, Name: "Xia", Sort: 1})
	l, err := st.ListBots(ctx, a, false)
	if err != nil || len(l) != 3 || l[0].ID != y.ID || l[1].ID != x.ID || l[2].ID != z.ID {
		t.Fatalf("order (sort, then created) = %+v %v", l, err)
	}
	yes, no := true, false
	ar, err := st.UpdateBot(ctx, a, y.ID, contracts.BotPatch{Archived: &yes})
	if err != nil || ar.ArchivedAt == nil {
		t.Fatalf("archive = %+v %v", ar, err)
	}
	if l, _ := st.ListBots(ctx, a, false); len(l) != 2 {
		t.Fatalf("active bots = %d, want 2", len(l))
	}
	if l, _ := st.ListBots(ctx, a, true); len(l) != 3 {
		t.Fatalf("all bots = %d, want 3", len(l))
	}
	if g, err := st.GetBot(ctx, a, y.ID); err != nil || g.ArchivedAt == nil {
		t.Fatalf("GetBot archived = %+v %v", g, err)
	}
	// Archiving again keeps the first timestamp.
	again, _ := st.UpdateBot(ctx, a, y.ID, contracts.BotPatch{Archived: &yes})
	if again.ArchivedAt == nil || !again.ArchivedAt.Equal(*ar.ArchivedAt) {
		t.Fatalf("re-archive moved archived_at: %v vs %v", again.ArchivedAt, ar.ArchivedAt)
	}
	un, err := st.UpdateBot(ctx, a, y.ID, contracts.BotPatch{Archived: &no})
	if err != nil || un.ArchivedAt != nil {
		t.Fatalf("unarchive = %+v %v", un, err)
	}
	if l, _ := st.ListBots(ctx, a, false); len(l) != 3 {
		t.Fatalf("after unarchive = %d, want 3", len(l))
	}
}

func defaultBot(t *testing.T, st BotsStore, plain, legacy, existing string) {
	ctx := context.Background()
	// No profile: "Synus", orb, colour 1.
	d, err := st.DefaultBot(ctx, plain)
	if err != nil || !d.IsDefault || d.Name != "Synus" || d.Handle != "synus" || d.Avatar.Shape != "orb" ||
		d.Avatar.Color != 1 || d.Avatar.LegacyColor != "" || d.MemoryPolicy != contracts.MemorySharedPrivate {
		t.Fatalf("plain default = %+v %v", d, err)
	}
	d2, err := st.DefaultBot(ctx, plain)
	if err != nil || d2.ID != d.ID {
		t.Fatalf("DefaultBot not idempotent: %+v %v", d2, err)
	}
	if l, _ := st.ListBots(ctx, plain, true); len(l) != 1 {
		t.Fatalf("plain user has %d bots", len(l))
	}
	// A later CreateBot is not default.
	if nb := mustBot(t, st, contracts.Bot{UserID: plain, Name: "Second"}); nb.IsDefault {
		t.Fatalf("second bot became default")
	}

	// Legacy profile: name, shape and the hex colour mapped to the palette.
	if err := st.SaveAgentProfile(ctx, legacy, contracts.AgentProfile{Name: "Iris Bot", Shape: "square", Color: "#8b5cf6"}); err != nil {
		t.Fatal(err)
	}
	lb, err := st.DefaultBot(ctx, legacy)
	if err != nil || lb.Name != "Iris Bot" || lb.Handle != "iris-bot" || lb.Avatar.Shape != "square" ||
		lb.Avatar.Color != 7 || lb.Avatar.LegacyColor != "#8b5cf6" || !lb.IsDefault {
		t.Fatalf("legacy default = %+v %v", lb, err)
	}
	if again, _ := st.DefaultBot(ctx, legacy); again.ID != lb.ID {
		t.Fatalf("legacy DefaultBot not idempotent")
	}

	// The user's first created bot is their default.
	first := mustBot(t, st, contracts.Bot{UserID: existing, Name: "Ops"})
	if got, err := st.DefaultBot(ctx, existing); err != nil || got.ID != first.ID {
		t.Fatalf("DefaultBot = %+v %v, want first bot %s", got, err, first.ID)
	}

	// Every legacy colour maps to its palette index; unknown hex -> 6.
	for hex, want := range map[string]int{
		"#2f7bff": 6, "#8b5cf6": 7, "#ec4899": 8, "#f97316": 1, "#eab308": 3,
		"#22c55e": 4, "#14b8a6": 5, "#a1a1a1": 10, "#123456": 6,
	} {
		u, err := st.CreateUser(ctx, fmt.Sprintf("c%s-%d@example.com", hex[1:], time.Now().UnixNano()), "N", "h")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveAgentProfile(ctx, u.ID, contracts.AgentProfile{Name: "A", Shape: "orb", Color: hex}); err != nil {
			t.Fatal(err)
		}
		if b, err := st.DefaultBot(ctx, u.ID); err != nil || b.Avatar.Color != want || b.Avatar.LegacyColor != hex {
			t.Fatalf("colour %s -> %+v %v, want %d", hex, b.Avatar, err, want)
		}
	}
}

func defaultBotRace(t *testing.T, st BotsStore, a string) {
	const n = 8
	var wg sync.WaitGroup
	ids := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b, err := st.DefaultBot(context.Background(), a)
			ids[i], errs[i] = b.ID, err
		}(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("DefaultBot #%d = %q %v, want %q", i, ids[i], errs[i], ids[0])
		}
	}
	if l, _ := st.ListBots(context.Background(), a, true); len(l) != 1 {
		t.Fatalf("%d bots after concurrent DefaultBot", len(l))
	}
}

// agentProfileShim: PUT /api/agent (SaveAgentProfile) and the default bot stay
// in sync both ways; the handle never changes.
func agentProfileShim(t *testing.T, st BotsStore, a string) {
	ctx := context.Background()
	if err := st.SaveAgentProfile(ctx, a, contracts.AgentProfile{Name: "Iris", Shape: "square", Color: "#8b5cf6"}); err != nil {
		t.Fatal(err)
	}
	d, err := st.DefaultBot(ctx, a)
	if err != nil || d.Handle != "iris" {
		t.Fatalf("default = %+v %v", d, err)
	}
	if err := st.SaveAgentProfile(ctx, a, contracts.AgentProfile{Name: "Nova", Shape: "blob", Color: "#22c55e"}); err != nil {
		t.Fatal(err)
	}
	g, _ := st.GetBot(ctx, a, d.ID)
	if g.Name != "Nova" || g.Handle != "iris" || g.Avatar.Shape != "blob" || g.Avatar.Color != 4 || g.Avatar.LegacyColor != "#22c55e" {
		t.Fatalf("after SaveAgentProfile bot = %+v", g)
	}
	if p, err := st.GetAgentProfile(ctx, a); err != nil || !p.Exists || p.Name != "Nova" || p.Shape != "blob" || p.Color != "#22c55e" {
		t.Fatalf("profile = %+v %v", p, err)
	}
	// Renaming the default bot shows through the old profile view.
	nn := "Echo"
	if _, err := st.UpdateBot(ctx, a, d.ID, contracts.BotPatch{Name: &nn}); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.GetAgentProfile(ctx, a); p.Name != "Echo" || !p.Exists {
		t.Fatalf("profile after bot rename = %+v", p)
	}
	// A non-default bot never touches the profile.
	other := mustBot(t, st, contracts.Bot{UserID: a, Name: "Other"})
	on := "Other 2"
	if _, err := st.UpdateBot(ctx, a, other.ID, contracts.BotPatch{Name: &on}); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.GetAgentProfile(ctx, a); p.Name != "Echo" {
		t.Fatalf("non-default rename changed profile: %+v", p)
	}
}

func botFolders(t *testing.T, st BotsStore, a, b string) {
	ctx := context.Background()
	if l, err := st.ListBotFolders(ctx, a); err != nil || len(l) != 0 {
		t.Fatalf("fresh folders = %+v %v", l, err)
	}
	work, err := st.SaveBotFolder(ctx, contracts.BotFolder{UserID: a, Name: "Work", Sort: 2})
	if err != nil || work.ID == "" || work.Name != "Work" || work.UserID != a {
		t.Fatalf("create folder = %+v %v", work, err)
	}
	home, _ := st.SaveBotFolder(ctx, contracts.BotFolder{UserID: a, Name: "Home", Sort: 1})
	l, _ := st.ListBotFolders(ctx, a)
	if len(l) != 2 || l[0].ID != home.ID || l[1].ID != work.ID {
		t.Fatalf("folder order = %+v", l)
	}
	work.Name, work.Collapsed = "Job", true
	up, err := st.SaveBotFolder(ctx, work)
	if err != nil || up.Name != "Job" || !up.Collapsed || up.ID != work.ID {
		t.Fatalf("update folder = %+v %v", up, err)
	}
	if _, err := st.SaveBotFolder(ctx, contracts.BotFolder{ID: work.ID, UserID: b, Name: "Stolen"}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B updated A's folder: %v", err)
	}
	if lb, _ := st.ListBotFolders(ctx, b); len(lb) != 0 {
		t.Fatalf("B sees %d folders", len(lb))
	}
	in := mustBot(t, st, contracts.Bot{UserID: a, Name: "In", FolderID: work.ID})
	out := mustBot(t, st, contracts.Bot{UserID: a, Name: "Out", FolderID: home.ID})
	if in.FolderID != work.ID {
		t.Fatalf("bot folder = %q", in.FolderID)
	}
	if err := st.DeleteBotFolder(ctx, b, work.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B deleted A's folder: %v", err)
	}
	if err := st.DeleteBotFolder(ctx, a, work.ID); err != nil {
		t.Fatalf("DeleteBotFolder: %v", err)
	}
	if g, _ := st.GetBot(ctx, a, in.ID); g.FolderID != "" {
		t.Fatalf("bot still in deleted folder: %q", g.FolderID)
	}
	if g, _ := st.GetBot(ctx, a, out.ID); g.FolderID != home.ID {
		t.Fatalf("other folder's bot moved: %q", g.FolderID)
	}
	if err := st.DeleteBotFolder(ctx, a, work.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if l, _ := st.ListBotFolders(ctx, a); len(l) != 1 || l[0].ID != home.ID {
		t.Fatalf("folders after delete = %+v", l)
	}
	// a bot can live in a project; making it the main bot takes it out again
	pb := mustBot(t, st, contracts.Bot{UserID: a, Name: "Projected", ProjectID: "proj-1"})
	if pb.ProjectID != "proj-1" {
		t.Fatalf("created project_id = %q", pb.ProjectID)
	}
	none := ""
	if g, err := st.UpdateBot(ctx, a, pb.ID, contracts.BotPatch{ProjectID: &none}); err != nil || g.ProjectID != "" {
		t.Fatalf("clear project_id = %+v %v", g, err)
	}
	pid := "proj-2"
	if g, err := st.UpdateBot(ctx, a, pb.ID, contracts.BotPatch{ProjectID: &pid}); err != nil || g.ProjectID != pid {
		t.Fatalf("set project_id = %+v %v", g, err)
	}
}

// botFields: the Phase 1 columns on threads, messages and tasks round-trip.
func botFields(t *testing.T, st BotsStore, a string) {
	ctx := context.Background()
	bot := mustBot(t, st, contracts.Bot{UserID: a, Name: "Helper"})
	th, err := st.CreateThread(ctx, a, contracts.Thread{Title: "DM", BotID: bot.ID, Kind: contracts.ThreadKindDM,
		Summary: "so far", SessionEpoch: 3, LastPreview: "hi there"})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := st.CreateThread(ctx, a, contracts.Thread{Title: "Old style"})
	if err != nil {
		t.Fatal(err)
	}
	chk := func(where string, g contracts.Thread) {
		t.Helper()
		if g.BotID != bot.ID || g.Kind != contracts.ThreadKindDM || g.Summary != "so far" || g.SessionEpoch != 3 || g.LastPreview != "hi there" {
			t.Fatalf("%s thread = %+v", where, g)
		}
	}
	g, err := st.GetThread(ctx, a, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	chk("get", g)
	list, _ := st.ListThreads(ctx, a)
	var found bool
	for _, x := range list {
		switch x.ID {
		case th.ID:
			chk("list", x)
			found = true
		case plain.ID:
			if x.BotID != "" || x.SessionEpoch != 0 || x.Summary != "" {
				t.Fatalf("plain thread = %+v", x)
			}
		}
	}
	if !found {
		t.Fatalf("thread missing from list")
	}

	if err := st.SaveMessage(ctx, a, contracts.Message{ID: "m1", ThreadID: th.ID, Role: "assistant", Content: "hello",
		AuthorKind: contracts.AuthorBot, AuthorBotID: bot.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMessage(ctx, a, contracts.Message{ID: "m2", ThreadID: th.ID, Role: "user", Content: "yo",
		AuthorKind: contracts.AuthorUser}); err != nil {
		t.Fatal(err)
	}
	msgs, err := st.ListMessages(ctx, a, th.ID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("messages = %+v %v", msgs, err)
	}
	if msgs[0].AuthorKind != contracts.AuthorBot || msgs[0].AuthorBotID != bot.ID ||
		msgs[1].AuthorKind != contracts.AuthorUser || msgs[1].AuthorBotID != "" {
		t.Fatalf("message authors = %+v", msgs)
	}

	tk, err := st.CreateTask(ctx, contracts.Task{UserID: a, ThreadID: th.ID, NodeID: "n1", Title: "t",
		BotID: bot.ID, Origin: contracts.OriginRoutine, Hop: 2})
	if err != nil {
		t.Fatal(err)
	}
	gt, err := st.GetTask(ctx, a, tk.ID)
	if err != nil || gt.BotID != bot.ID || gt.Origin != contracts.OriginRoutine || gt.Hop != 2 {
		t.Fatalf("task = %+v %v", gt, err)
	}
	steps := 1
	ut, err := st.UpdateTask(ctx, a, tk.ID, contracts.TaskPatch{StepsDone: &steps})
	if err != nil || ut.BotID != bot.ID || ut.Origin != contracts.OriginRoutine || ut.Hop != 2 {
		t.Fatalf("updated task = %+v %v", ut, err)
	}
	tl, _ := st.ListTasks(ctx, a, "")
	if len(tl) != 1 || tl[0].BotID != bot.ID || tl[0].Hop != 2 {
		t.Fatalf("task list = %+v", tl)
	}
}

// threadSetters: SetThreadSession / SetThreadPreview round-trip, their caps and
// ErrNotFound, and SaveMessage maintaining last_preview.
func threadSetters(t *testing.T, st BotsStore, a, b string) {
	ctx := context.Background()
	th, err := st.CreateThread(ctx, a, contracts.Thread{Title: "DM", Kind: contracts.ThreadKindDM})
	if err != nil {
		t.Fatal(err)
	}
	get := func() contracts.Thread {
		t.Helper()
		g, err := st.GetThread(ctx, a, th.ID)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}

	if err := st.SetThreadSession(ctx, a, th.ID, 2, "earlier: we planned the trip"); err != nil {
		t.Fatal(err)
	}
	if g := get(); g.SessionEpoch != 2 || g.Summary != "earlier: we planned the trip" {
		t.Fatalf("after SetThreadSession: %+v", g)
	}
	long := strings.Repeat("é", contracts.MaxThreadSummaryRunes+50)
	if err := st.SetThreadSession(ctx, a, th.ID, 3, long); err != nil {
		t.Fatal(err)
	}
	if g := get(); g.SessionEpoch != 3 || len([]rune(g.Summary)) != contracts.MaxThreadSummaryRunes {
		t.Fatalf("summary cap: epoch %d, %d runes", g.SessionEpoch, len([]rune(g.Summary)))
	}

	if err := st.SetThreadPreview(ctx, a, th.ID, "  line one\n\tline   two  "); err != nil {
		t.Fatal(err)
	}
	if g := get(); g.LastPreview != "line one line two" {
		t.Fatalf("preview = %q", g.LastPreview)
	}
	if err := st.SetThreadPreview(ctx, a, th.ID, strings.Repeat("x", 500)); err != nil {
		t.Fatal(err)
	}
	if g := get(); len([]rune(g.LastPreview)) != contracts.MaxThreadPreviewRunes || !strings.HasSuffix(g.LastPreview, "…") {
		t.Fatalf("preview cap: %q", g.LastPreview)
	}

	// Unknown and foreign threads.
	for _, c := range []struct{ user, id string }{{a, "no-such-thread"}, {b, th.ID}} {
		if err := st.SetThreadSession(ctx, c.user, c.id, 9, "x"); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("SetThreadSession(%s): %v", c.id, err)
		}
		if err := st.SetThreadPreview(ctx, c.user, c.id, "x"); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("SetThreadPreview(%s): %v", c.id, err)
		}
	}
	if g := get(); g.SessionEpoch != 3 {
		t.Fatalf("foreign write changed the thread: %+v", g)
	}

	// SaveMessage keeps last_preview for user/assistant messages only.
	save := func(id, role, content string) {
		t.Helper()
		if err := st.SaveMessage(ctx, a, contracts.Message{ID: id, ThreadID: th.ID, Role: role, Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	save("p1", "user", "hello\n  there")
	if g := get(); g.LastPreview != "hello there" {
		t.Fatalf("after user message: %q", g.LastPreview)
	}
	save("p2", "assistant", strings.Repeat("ab ", 100))
	if g := get(); len([]rune(g.LastPreview)) != contracts.MaxThreadPreviewRunes || !strings.HasPrefix(g.LastPreview, "ab ab") {
		t.Fatalf("after assistant message: %q", g.LastPreview)
	}
	want := get().LastPreview
	save("p3", "system", "rolled over")
	save("p4", "user", "   ")
	if g := get(); g.LastPreview != want {
		t.Fatalf("system/blank message changed preview: %q", g.LastPreview)
	}
}
