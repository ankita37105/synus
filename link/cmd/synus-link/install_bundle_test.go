package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/synus/link/internal/config"
	"github.com/synus/link/internal/update"
)

// fixtureBundle is an overlay-only agent bundle (no pyproject.toml, so no uv): one wrapping
// directory, a preflight that passes and an overlay hook that leaves a marker.
func fixtureBundle(t *testing.T, marker string) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"synus-agent/README.md":                        "fixture\n",
		"synus-agent/scripts/synus/preflight.sh":       "#!/bin/bash\necho '{\"ok\":true}'\n",
		"synus-agent/scripts/synus/install_overlay.sh": "#!/bin/bash\nset -e\necho \"overlay for $SYNUS_VERSION\"\nprintf '%s' \"$SYNUS_VERSION\" > \"$SYNUS_VERSION_DIR/" + marker + "\"\n",
	}
	for _, d := range []string{"synus-agent/", "synus-agent/scripts/", "synus-agent/scripts/synus/"} {
		_ = tw.WriteHeader(&tar.Header{Name: d, Typeflag: tar.TypeDir, Mode: 0o755})
	}
	for name, body := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	p := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return p, hex.EncodeToString(sum[:])
}

func TestInstallBundleFixture(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	probe := t.TempDir()
	if err := os.Symlink("x", filepath.Join(probe, "l")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks unavailable:", err)
		}
		t.Fatal(err)
	}
	paths := config.Paths{Home: t.TempDir(), State: t.TempDir()}
	file, sum := fixtureBundle(t, "overlay-ran")

	// Bad arguments are refused before anything is touched.
	if err := cmdInstallBundle(paths, []string{"--file", file, "--version", "../x", "--sha256", sum}); err == nil {
		t.Fatal("bad version accepted")
	}
	if err := cmdInstallBundle(paths, []string{"--file", file, "--version", "1.0.0+abc", "--sha256", strings.Repeat("0", 64)}); err == nil {
		t.Fatal("wrong sha256 accepted")
	}
	if _, err := os.Stat(filepath.Join(paths.Home, "versions", "1.0.0+abc")); err == nil {
		t.Fatal("a refused bundle left a version dir")
	}

	if err := cmdInstallBundle(paths, []string{"--file", file, "--version", "1.0.0+abc", "--sha256", sum}); err != nil {
		t.Fatal(err)
	}
	o := &update.OSEnv{Home: paths.Home}
	if v, _ := o.CurrentVersion(); v != "1.0.0+abc" {
		t.Fatalf("current = %q", v)
	}
	vdir := filepath.Join(paths.Home, "versions", "1.0.0+abc")
	if b, err := os.ReadFile(filepath.Join(vdir, "overlay-ran")); err != nil || string(b) != "1.0.0+abc" {
		t.Fatalf("overlay hook did not run: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(vdir, "README.md")); err != nil {
		t.Fatal("wrapping directory not flattened")
	}

	// Re-running the installer with the same bundle keeps the live install.
	live := filepath.Join(vdir, "live-file")
	_ = os.WriteFile(live, []byte("x"), 0o600)
	if err := cmdInstallBundle(paths, []string{"--file", file, "--version", "1.0.0+abc", "--sha256", sum}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatal("re-install of the active version replaced it")
	}

	// Two more versions: only the current and the previous one stay.
	for _, v := range []string{"1.1.0+def", "1.2.0+ghi"} {
		if err := cmdInstallBundle(paths, []string{"--file", file, "--version", v, "--sha256", sum}); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(paths.Home, "versions"))
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "1.1.0+def,1.2.0+ghi" {
		t.Fatalf("versions = %v", names)
	}
}
