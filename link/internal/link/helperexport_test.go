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
	if err != nil || len(files) != 0 {
		t.Fatalf("over total: %+v %v", files, err)
	}
}
