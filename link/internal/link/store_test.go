package link

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/link/internal/envfile"
	"github.com/synus/link/internal/spool"
	"github.com/synus/link/internal/update"
	"github.com/synus/link/internal/vault"
)

// TestSpoolStoreEndToEnd drives the installed-node path: link-side SpoolStore ->
// spool -> apply-side ApplyJob writing the agent home.
func TestSpoolStoreEndToEnd(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	if err := spool.Init(dir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // stands in for synus-apply.path + synus-apply.service
		defer wg.Done()
		for ctx.Err() == nil {
			_ = spool.Process(dir, nil, func(j spool.Job) spool.Result { return ApplyJob(ctx, home, dir, j) })
			time.Sleep(10 * time.Millisecond)
		}
	}()
	defer func() { cancel(); wg.Wait() }()

	s := &SpoolStore{Spool: &spool.Client{Dir: dir, Poll: 10 * time.Millisecond}, Timeout: 10 * time.Second}
	if err := s.PutModel(ctx, "m1", "Groq", vault.ModelMeta{Provider: "groq"}, "gsk-SECRET"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutEnv(ctx, "e1", "GH", vault.EnvMeta{SiteURL: "https://github.com"}, vault.EnvCreds{Username: "u", Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyConfig(ctx, PushConfigData{AgentName: "Nova", Rules: []Rule{{ID: "r", Action: "pay", Mode: "ask"}}}); err != nil {
		t.Fatal(err)
	}
	vars, _ := envfile.Parse(filepath.Join(home, ".env"))
	if vars[vault.EnvVarName("m1")] != "gsk-SECRET" {
		t.Fatalf("%v", vars)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "permissions.json")); !strings.Contains(string(b), "ask_first") {
		t.Fatalf("permissions: %s", b)
	}
	// Errors from the apply side come back as errors (and the job is gone).
	if err := s.PutModel(ctx, "m2", "x", vault.ModelMeta{Provider: "custom", BaseURL: "http://evil"}, "k"); err == nil {
		t.Fatal("invalid base_url accepted through the spool")
	}
	if err := s.Delete(ctx, "m1"); err != nil {
		t.Fatal(err)
	}
	vars, _ = envfile.Parse(filepath.Join(home, ".env"))
	if _, ok := vars[vault.EnvVarName("m1")]; ok {
		t.Fatal("delete not applied")
	}

	// Bundle extract through a blob, as SpoolEnv does.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "synus-agent-1.0.0/pyproject.toml", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
	_, _ = tw.Write([]byte("x"))
	_ = tw.Close()
	_ = gz.Close()
	tb := filepath.Join(t.TempDir(), "b.tgz")
	_ = os.WriteFile(tb, buf.Bytes(), 0o600)
	sum, _ := update.FileSHA256(tb)
	se := &update.SpoolEnv{Spool: s.Spool}
	if err := se.Extract(ctx, tb, "1.0.0", strings.Repeat("0", 64)); err == nil {
		t.Fatal("apply side accepted a bundle whose sha256 does not match")
	}
	if err := se.Extract(ctx, tb, "1.0.0", sum); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "versions", "1.0.0", "pyproject.toml")); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(spool.BlobsDir(dir)); len(ents) != 0 {
		t.Fatal("bundle blob left in the spool")
	}
}

func TestEnsureProject(t *testing.T) {
	root := filepath.Join(t.TempDir(), "projects")
	s := &DirectStore{Vault: &vault.Vault{Home: t.TempDir()}, ProjectsRoot: root}
	if err := s.EnsureProject(context.Background(), "my-site"); err != nil {
		t.Fatal(err)
	}
	if !dirExists(filepath.Join(root, "my-site")) {
		t.Fatal("directory not created")
	}
	for _, bad := range []string{"", "../x", "A", "a/b", ".hidden", strings.Repeat("a", 64)} {
		if err := s.EnsureProject(context.Background(), bad); err == nil {
			t.Errorf("slug %q must be refused", bad)
		}
	}
	// The apply side performs the same job.
	t.Setenv(ProjectsDirEnv, root)
	if res := ApplyJob(context.Background(), t.TempDir(), "", spool.Job{Op: spool.OpEnsureProject, Slug: "other"}); !res.OK || !dirExists(filepath.Join(root, "other")) {
		t.Fatalf("apply: %+v", res)
	}
}
