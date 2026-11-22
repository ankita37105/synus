package link

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/synus/link/internal/spool"
)

// TestExportHelperFilesThroughSpool drives the installed-server path: the link cannot read the
// agent home, so an export_files job (as the agent user) copies the helper's files into blobs/.
func TestExportHelperFilesThroughSpool(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, ".synus")
	proj := filepath.Join(base, "synus", "projects", "demo")
	other := filepath.Join(base, "synus", "projects", "other")
	for _, d := range []string{home, proj, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(proj, "out.csv"), "a,b\n1,2\n")
	writeFile(t, filepath.Join(other, "secret.txt"), "not this task's")
	writeFile(t, filepath.Join(proj, ".hidden"), "x")
	dir := t.TempDir()
	if err := spool.Init(dir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			_ = spool.Process(dir, nil, func(j spool.Job) spool.Result { return ApplyJob(ctx, home, dir, j) })
			time.Sleep(10 * time.Millisecond)
		}
	}()
	defer func() { cancel(); wg.Wait() }()

	s := &SpoolStore{Spool: &spool.Client{Dir: dir, Poll: 10 * time.Millisecond}, Timeout: 10 * time.Second}
	files, err := s.ExportFiles(ctx, exportArgs{Task: "task-1", WorkDir: proj,
		Paths: []string{"out.csv", filepath.Join(proj, "out.csv"), "../other/secret.txt", ".hidden", "missing.txt"}, Max: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	files, skipped := splitExported(files)
	if len(skipped) != 3 || skipped[0].Skip == "" {
		t.Fatalf("skipped %+v", skipped)
	}
	if len(files) != 2 || files[0].Path != "out.csv" || files[0].Size != 8 {
		t.Fatalf("exported %+v", files)
	}
	f, err := s.OpenExported(files[0].Blob)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "a,b\n1,2\n" {
		t.Fatalf("content %q", b)
	}
	s.RemoveExported(files[0].Blob)
	if _, err := os.Stat(filepath.Join(spool.BlobsDir(dir), files[0].Blob)); !os.IsNotExist(err) {
		t.Fatal("blob not removed")
	}
	// Only helper blobs can be opened (not a bundle or a path).
	if _, err := s.OpenExported("../jobs/x"); err == nil {
		t.Fatal("opened a non-helper blob")
	}
	// A work_dir that is not a project directory is refused.
	if _, err := s.ExportFiles(ctx, exportArgs{Task: "task-1", WorkDir: base, Paths: []string{"x"}}); err == nil {
		t.Fatal("non-project work_dir accepted")
	}
	// The per-job total caps what is copied.
	files, err = s.ExportFiles(ctx, exportArgs{Task: "task-1", WorkDir: proj, Paths: []string{"out.csv"}, Max: 1 << 20, Total: 4})
	if files, _ = splitExported(files); err != nil || len(files) != 0 {
		t.Fatalf("over total: %+v %v", files, err)
	}
}

// splitExported separates exported copies from skipped entries (Blob "").
func splitExported(in []exportedFile) (files, skipped []exportedFile) {
	for _, f := range in {
		if f.Blob == "" {
			skipped = append(skipped, f)
		} else {
			files = append(files, f)
		}
	}
	return files, skipped
}

// TestExportHelperFilesChatFolder: a quick chat without a project (work_dir "") exports from its
// own ~/synus/chats/<thread>/ folder, never another chat's, and with since set only files the
// helper changed.
func TestExportHelperFilesChatFolder(t *testing.T) {
	t.Setenv(ProjectsDirEnv, "")
	t.Setenv(InboxEnv, "")
	base := t.TempDir()
	home := filepath.Join(base, ".synus")
	chat := filepath.Join(base, "synus", "chats", "a59fda1e")
	other := filepath.Join(base, "synus", "chats", "otherthread")
	for _, d := range []string{home, chat, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(chat, "planets-1.csv"), "name,moons\n")
	writeFile(t, filepath.Join(chat, "old.md"), "written long before the helper")
	writeFile(t, filepath.Join(other, "theirs.md"), "another chat")
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(chat, "old.md"), old, old)
	spoolDir := t.TempDir()
	if err := spool.Init(spoolDir); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(chat, "planets-1.csv"), filepath.Join(chat, "old.md"), filepath.Join(other, "theirs.md")}

	out, err := ExportHelperFiles(home, spoolDir, exportArgs{Task: "task-1", Thread: "a59fda1e", Paths: paths})
	if err != nil {
		t.Fatal(err)
	}
	files, skipped := splitExported(out)
	if len(files) != 2 || len(skipped) != 1 || skipped[0].Path != paths[2] {
		t.Fatalf("thread scope: files %+v skipped %+v", files, skipped)
	}
	// since: a file the helper did not change is skipped with the reason.
	out, err = ExportHelperFiles(home, spoolDir, exportArgs{Task: "task-1", Thread: "a59fda1e", Paths: paths,
		Since: time.Now().Add(-time.Minute).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	files, skipped = splitExported(out)
	if len(files) != 1 || files[0].Path != paths[0] || len(skipped) != 2 || skipped[0].Skip != errUnchanged.Error() {
		t.Fatalf("since: files %+v skipped %+v", files, skipped)
	}
	// No thread (or an invalid one): no chat folder is allowed.
	for _, th := range []string{"", "../a59fda1e", ".x"} {
		out, err = ExportHelperFiles(home, spoolDir, exportArgs{Task: "task-1", Thread: th, Paths: paths[:1]})
		if files, _ = splitExported(out); err != nil || len(files) != 0 {
			t.Fatalf("thread %q exported %+v %v", th, files, err)
		}
	}
}

// TestUploadScopeChatAndProject is the scope rule: a project run sees only its project; a chat
// run sees its chat folder and the rest of the home, but not other chats, projects, the inbox or
// hidden paths.
func TestUploadScopeChatAndProject(t *testing.T) {
	t.Setenv(ProjectsDirEnv, "")
	t.Setenv(InboxEnv, "")
	t.Setenv("SYNUS_OUTBOX", "")
	base := t.TempDir()
	h := &Handler{Home: filepath.Join(base, ".synus")}
	mk := func(rel string) string {
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, p, "x")
		r, _ := filepath.EvalSymlinks(p)
		return r
	}
	chatFile := mk("synus/chats/th1/out.csv")
	chatHidden := mk("synus/chats/th1/.env")
	otherChat := mk("synus/chats/th2/out.csv")
	projFile := mk("synus/projects/seo/kw.csv")
	otherProj := mk("synus/projects/other/kw.csv")
	inbox := mk("synus/inbox/task-x/up.pdf")
	homeFile := mk("notes.md")
	sshKey := mk(".ssh/id_rsa")
	proj := filepath.Dir(projFile)

	chat := h.uploadScopeAt("", "th1")
	project := h.uploadScopeAt(proj, "th1")
	noThread := h.uploadScopeAt("", "")
	for _, c := range []struct {
		name string
		sc   uploadScope
		p    string
		want bool
	}{
		{"own chat folder", chat, chatFile, true},
		{"home file in a chat", chat, homeFile, true},
		{"hidden in chat folder", chat, chatHidden, false},
		{"other chat", chat, otherChat, false},
		{"project from a chat", chat, projFile, false},
		{"inbox from a chat", chat, inbox, false},
		{"ssh key", chat, sshKey, false},
		{"chat without thread", noThread, chatFile, false},
		{"own project", project, projFile, true},
		{"other project", project, otherProj, false},
		{"chat folder from a project run", project, chatFile, false},
		{"home from a project run", project, homeFile, false},
	} {
		if got := c.sc.allows(c.p); got != c.want {
			t.Errorf("%s: allows(%s) = %v, want %v", c.name, c.p, got, c.want)
		}
	}
}
