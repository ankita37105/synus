package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// preBotsFixture builds a data dir the way the hub did before bots: the control
// schema with the v2.1 task columns but no bot columns/tables, and a vault with
// the old threads/messages columns. It returns the dir.
func preBotsFixture(t *testing.T, userID string) string {
	t.Helper()
	registerDriver()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "vaults"), 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := openDB(filepath.Join(dir, "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(schemaControl); err != nil {
		t.Fatal(err)
	}
	if err := migrateProjects(c); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users(id, email, name, pw_hash, created_at) VALUES('` + userID + `','a@b.c','A','x',1)`,
		`INSERT INTO agent_profiles(user_id, name, shape, color, updated_at) VALUES('` + userID + `','Jarvis','spark','#22c55e',1)`,
		`INSERT INTO tasks(id, user_id, thread_id, node_id, title, status, started_at) VALUES('t1','` + userID + `','th1','n','x','done',1)`,
		`INSERT INTO tasks(id, user_id, thread_id, node_id, title, status, started_at) VALUES('t2','` + userID + `','th2','n','y','done',2)`,
	} {
		if _, err := c.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	c.Close()

	v, err := openDB(filepath.Join(dir, "vaults", userID+".db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE threads(id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', node_id TEXT NOT NULL DEFAULT '',
		   created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL DEFAULT 0, project_id TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE messages(id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, role TEXT NOT NULL, content TEXT NOT NULL,
		   task_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, read_at INTEGER)`,
		`INSERT INTO threads(id, title, created_at, updated_at) VALUES('th1','one',1,1),('th2','two',2,2)`,
		`INSERT INTO messages(id, thread_id, role, content, created_at) VALUES
		   ('m1','th1','user','hi',1),('m2','th1','assistant','hello',2),('m3','th2','system','note',3)`,
	} {
		if _, err := v.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	v.Close()
	return dir
}

func openAt(t *testing.T, dir string) *Store {
	t.Helper()
	cs, err := New(dir, []byte("test-master-key"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return cs.(*Store)
}

func checkBackfill(t *testing.T, s *Store, uid, botID string) {
	t.Helper()
	ctx := context.Background()
	ths, err := s.ListThreads(ctx, uid)
	if err != nil || len(ths) != 2 {
		t.Fatalf("threads: %v %v", ths, err)
	}
	for _, th := range ths {
		if th.BotID != botID || th.Kind != contracts.ThreadKindTopic {
			t.Fatalf("thread %s: bot=%q kind=%q, want %q topic", th.ID, th.BotID, th.Kind, botID)
		}
	}
	for _, id := range []string{"t1", "t2"} {
		tk, err := s.GetTask(ctx, uid, id)
		if err != nil || tk.BotID != botID {
			t.Fatalf("task %s: %+v %v", id, tk, err)
		}
	}
	want := map[string]string{"m1": "user", "m2": "bot", "m3": "system"}
	for _, th := range []string{"th1", "th2"} {
		ms, err := s.ListMessages(ctx, uid, th)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.AuthorKind != want[m.ID] {
				t.Fatalf("message %s author_kind %q, want %q", m.ID, m.AuthorKind, want[m.ID])
			}
		}
	}
	// Stored, not only derived on read.
	v, _ := s.vault(uid)
	var n int
	if err := v.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE author_kind = ''`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("messages with empty author_kind: %d %v", n, err)
	}
}

func TestBotsBackfillPreBotsFixture(t *testing.T) {
	needFTS5(t)
	ctx := context.Background()
	const uid = "u1"
	dir := preBotsFixture(t, uid)

	s := openAt(t, dir)
	// Before DefaultBot: kind is already backfilled, bot_id still ''.
	th, err := s.GetThread(ctx, uid, "th1")
	if err != nil || th.Kind != contracts.ThreadKindTopic || th.BotID != "" {
		t.Fatalf("pre-default thread: %+v %v", th, err)
	}
	b, err := s.DefaultBot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if !b.IsDefault || b.Name != "Jarvis" || b.Handle != "jarvis" || b.Avatar.Shape != "spark" ||
		b.Avatar.Color != 4 || b.Avatar.LegacyColor != "#22c55e" || b.MemoryPolicy != contracts.MemorySharedPrivate {
		t.Fatalf("default bot from profile: %+v", b)
	}
	checkBackfill(t, s, uid, b.ID)
	b2, err := s.DefaultBot(ctx, uid)
	if err != nil || b2.ID != b.ID {
		t.Fatalf("second DefaultBot: %+v %v", b2, err)
	}
	s.Close()

	// Reopen: everything runs again and changes nothing.
	s = openAt(t, dir)
	defer s.Close()
	b3, err := s.DefaultBot(ctx, uid)
	if err != nil || b3.ID != b.ID {
		t.Fatalf("DefaultBot after reopen: %+v %v", b3, err)
	}
	bots, err := s.ListBots(ctx, uid, true)
	if err != nil || len(bots) != 1 {
		t.Fatalf("bots after reopen: %+v %v", bots, err)
	}
	checkBackfill(t, s, uid, b.ID)
	// The legacy profile view still works and matches the bot.
	p, err := s.GetAgentProfile(ctx, uid)
	if err != nil || !p.Exists || p.Name != "Jarvis" || p.Shape != "spark" || p.Color != "#22c55e" {
		t.Fatalf("agent profile: %+v %v", p, err)
	}
}

func TestBotsCRUDAndProfileShim(t *testing.T) {
	needFTS5(t)
	ctx := context.Background()
	s := newTestStore(t)
	const uid = "u2"
	if _, err := s.control.Exec(`INSERT INTO users(id, email, name, pw_hash, created_at) VALUES(?,?,?,?,?)`, uid, "u2@x", "", "x", 1); err != nil {
		t.Fatal(err)
	}

	if bots, err := s.ListBots(ctx, uid, false); err != nil || len(bots) != 0 {
		t.Fatalf("empty list: %v %v", bots, err)
	}
	a, err := s.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Chief of Staff"})
	if err != nil || !a.IsDefault || a.Handle != "chief-of-staff" || a.MemoryPolicy != contracts.MemorySharedPrivate {
		t.Fatalf("first bot: %+v %v", a, err)
	}
	b, err := s.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Chief of staff!", Sort: 1})
	if err != nil || b.IsDefault || b.Handle != "chief-of-staff-2" {
		t.Fatalf("second bot: %+v %v", b, err)
	}
	c, err := s.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Chief  of staff", Sort: 2})
	if err != nil || c.Handle != "chief-of-staff-3" {
		t.Fatalf("third bot: %+v %v", c, err)
	}
	if d, err := s.DefaultBot(ctx, uid); err != nil || d.ID != a.ID {
		t.Fatalf("DefaultBot: %+v %v", d, err)
	}
	if _, err := s.GetBot(ctx, "other", a.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("cross-user get: %v", err)
	}

	f, err := s.SaveBotFolder(ctx, contracts.BotFolder{UserID: uid, Name: "Work"})
	if err != nil || f.ID == "" {
		t.Fatal(err)
	}
	yes := true
	up, err := s.UpdateBot(ctx, uid, b.ID, contracts.BotPatch{FolderID: &f.ID, Archived: &yes})
	if err != nil || up.FolderID != f.ID || up.ArchivedAt == nil {
		t.Fatalf("update: %+v %v", up, err)
	}
	if bots, _ := s.ListBots(ctx, uid, false); len(bots) != 2 {
		t.Fatalf("archived hidden: %d", len(bots))
	}
	if bots, _ := s.ListBots(ctx, uid, true); len(bots) != 3 || bots[1].ID != b.ID {
		t.Fatalf("with archived, ordered: %+v", bots)
	}
	no := false
	if up, _ := s.UpdateBot(ctx, uid, b.ID, contracts.BotPatch{Archived: &no}); up.ArchivedAt != nil {
		t.Fatal("unarchive")
	}
	if err := s.DeleteBotFolder(ctx, uid, f.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetBot(ctx, uid, b.ID); got.FolderID != "" {
		t.Fatalf("bot still in deleted folder: %q", got.FolderID)
	}
	if fs, _ := s.ListBotFolders(ctx, uid); len(fs) != 0 {
		t.Fatalf("folders: %+v", fs)
	}
	bad := "nope"
	if _, err := s.UpdateBot(ctx, uid, a.ID, contracts.BotPatch{MemoryPolicy: &bad}); err == nil {
		t.Fatal("invalid memory policy accepted")
	}

	// PUT /api/agent shim: saving the profile renames the default bot.
	if err := s.SaveAgentProfile(ctx, uid, contracts.AgentProfile{Name: "Friday", Shape: "blob", Color: "#ec4899"}); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetBot(ctx, uid, a.ID)
	if d.Name != "Friday" || d.Avatar.Shape != "blob" || d.Avatar.Color != 8 || d.Handle != "chief-of-staff" {
		t.Fatalf("synced default bot: %+v", d)
	}
	// Renaming the bot shows through the legacy view.
	n := "Edith"
	if _, err := s.UpdateBot(ctx, uid, a.ID, contracts.BotPatch{Name: &n, Avatar: &contracts.BotAvatar{Shape: "orb", Color: 9}}); err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetAgentProfile(ctx, uid)
	if p.Name != "Edith" || p.Shape != "orb" || p.Color != "#2f7bff" || !p.Exists {
		t.Fatalf("profile view: %+v", p)
	}

	// New thread/task/message columns round-trip.
	th, err := s.CreateThread(ctx, uid, contracts.Thread{Title: "dm", BotID: a.ID, Kind: contracts.ThreadKindDM, SessionEpoch: 2, Summary: "sum"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMessage(ctx, uid, contracts.Message{ThreadID: th.ID, Role: "assistant", Content: "hello\nthere", AuthorBotID: a.ID}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetThread(ctx, uid, th.ID)
	if got.BotID != a.ID || got.Kind != "dm" || got.SessionEpoch != 2 || got.Summary != "sum" || got.LastPreview != "hello there" {
		t.Fatalf("thread round trip: %+v", got)
	}
	ms, _ := s.ListMessages(ctx, uid, th.ID)
	if len(ms) != 1 || ms[0].AuthorKind != contracts.AuthorBot || ms[0].AuthorBotID != a.ID {
		t.Fatalf("message round trip: %+v", ms)
	}
	tk, err := s.CreateTask(ctx, contracts.Task{UserID: uid, ThreadID: th.ID, NodeID: "n", BotID: b.ID, Origin: contracts.OriginRoutine, Hop: 3})
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetTask(ctx, uid, tk.ID); g.BotID != b.ID || g.Origin != "routine" || g.Hop != 3 {
		t.Fatalf("task round trip: %+v", g)
	}
}

func TestBotsSetDefaultKeepsThreadOwnership(t *testing.T) {
	needFTS5(t)
	ctx := context.Background()
	s := newTestStore(t)
	const uid = "u9"
	if _, err := s.control.Exec(`INSERT INTO users(id, email, name, pw_hash, created_at) VALUES(?,?,?,?,?)`, uid, "u9@x", "", "x", 1); err != nil {
		t.Fatal(err)
	}
	old, err := s.DefaultBot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	nb, err := s.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Second"})
	if err != nil || nb.IsDefault {
		t.Fatalf("second: %+v %v", nb, err)
	}
	th, err := s.CreateThread(ctx, uid, contracts.Thread{Title: "legacy"})
	if err != nil || th.BotID != "" {
		t.Fatalf("thread: %+v %v", th, err)
	}
	got, prev, err := s.SetDefaultBot(ctx, uid, nb.ID)
	if err != nil || !got.IsDefault || got.ID != nb.ID {
		t.Fatalf("switch: %+v %v", got, err)
	}
	if err != nil || prev.ID != old.ID || prev.IsDefault {
		t.Fatalf("previous default = %+v (%v), want %s", prev, err, old.ID)
	}
	if again, prev2, err := s.SetDefaultBot(ctx, uid, nb.ID); err != nil || again.ID != nb.ID || prev2.ID != nb.ID {
		t.Fatalf("no-op switch: %+v %+v %v", again, prev2, err)
	}
	if d, _ := s.DefaultBot(ctx, uid); d.ID != nb.ID {
		t.Fatalf("default = %s", d.ID)
	}
	if o, _ := s.GetBot(ctx, uid, old.ID); o.IsDefault {
		t.Fatal("old bot still default")
	}
	if tt, err := s.GetThread(ctx, uid, th.ID); err != nil || tt.BotID != old.ID {
		t.Fatalf("thread owner = %q (%v), want %q", tt.BotID, err, old.ID)
	}
	// A thread created now (empty bot_id) belongs to the new default.
	th2, _ := s.CreateThread(ctx, uid, contracts.Thread{Title: "new"})
	if _, err := s.DefaultBot(ctx, uid); err != nil {
		t.Fatal(err)
	}
	if tt, _ := s.GetThread(ctx, uid, th2.ID); tt.BotID != "" && tt.BotID != nb.ID { // "" resolves to the default
		t.Fatalf("new thread owner = %q, want %q", tt.BotID, nb.ID)
	}
	// Archived bots are refused; unknown ids are not found.
	yes := true
	arch, _ := s.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Gone"})
	if _, err := s.UpdateBot(ctx, uid, arch.ID, contracts.BotPatch{Archived: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetDefaultBot(ctx, uid, arch.ID); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("archived: %v", err)
	}
	if _, _, err := s.SetDefaultBot(ctx, uid, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if d, _ := s.DefaultBot(ctx, uid); d.ID != nb.ID {
		t.Fatalf("default changed after refusals: %s", d.ID)
	}
	// The legacy profile view follows the new default.
	if p, _ := s.GetAgentProfile(ctx, uid); p.Name != "Second" {
		t.Fatalf("profile = %+v", p)
	}
}

// Concurrent switches serialize under defaultBotMu: exactly one default
// remains and every call reports a previous default that existed.
func TestBotsSetDefaultConcurrent(t *testing.T) {
	needFTS5(t)
	ctx := context.Background()
	s := newTestStore(t)
	const uid = "u10"
	if _, err := s.control.Exec(`INSERT INTO users(id, email, name, pw_hash, created_at) VALUES(?,?,?,?,?)`, uid, "u10@x", "", "x", 1); err != nil {
		t.Fatal(err)
	}
	first, err := s.DefaultBot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{first.ID}
	for _, n := range []string{"B", "C", "D"} {
		b, err := s.CreateBot(ctx, contracts.Bot{UserID: uid, Name: n})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, b.ID)
	}
	var wg sync.WaitGroup
	for _, id := range ids[1:] {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			got, prev, err := s.SetDefaultBot(ctx, uid, id)
			if err != nil || got.ID != id || prev.ID == "" {
				t.Errorf("switch %s: %+v %+v %v", id, got, prev, err)
			}
		}(id)
	}
	wg.Wait()
	bots, err := s.ListBots(ctx, uid, false)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, b := range bots {
		if b.IsDefault {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d default bots", n)
	}
}
