package link

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// shortTempDir returns a short directory (unix socket paths are limited to ~100 bytes).
func shortTempDir(t *testing.T) (string, error) {
	d, err := os.MkdirTemp("", "sl")
	if err == nil {
		t.Cleanup(func() { _ = os.RemoveAll(d) })
	}
	return d, err
}
