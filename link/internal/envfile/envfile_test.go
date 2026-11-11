package envfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestManagedBlockPreservesOutsideAndRoundTrips(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	_ = os.WriteFile(p, []byte("API_SERVER_KEY=abc\n# comment\nFOO=bar\n"), 0o600)
	err := UpdateManaged(p, func(v map[string]string) error {
		v["SYNUS_KEY_A"] = "sk-plain"
		v["SYNUS_KEY_B"] = `we"ird \ value #1`
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := Parse(p)
	if all["API_SERVER_KEY"] != "abc" || all["FOO"] != "bar" || all["SYNUS_KEY_A"] != "sk-plain" || all["SYNUS_KEY_B"] != `we"ird \ value #1` {
		t.Fatalf("parsed %v", all)
	}
	// Second update keeps earlier entries, removes one.
	_ = UpdateManaged(p, func(v map[string]string) error { delete(v, "SYNUS_KEY_A"); return nil })
	m, _ := Managed(p)
	if len(m) != 1 || m["SYNUS_KEY_B"] == "" {
		t.Fatalf("managed %v", m)
	}
	raw, _ := os.ReadFile(p)
	if string(raw[:len("API_SERVER_KEY=abc")]) != "API_SERVER_KEY=abc" {
		t.Fatalf("outside content changed: %q", raw)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
	}
	// Emptying the block removes the markers entirely.
	_ = UpdateManaged(p, func(v map[string]string) error { delete(v, "SYNUS_KEY_B"); return nil })
	raw, _ = os.ReadFile(p)
	if string(raw) != "API_SERVER_KEY=abc\n# comment\nFOO=bar\n" {
		t.Fatalf("got %q", raw)
	}
}

func TestRejectsNewlines(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	err := UpdateManaged(p, func(v map[string]string) error { v["K"] = "a\nb"; return nil })
	if err == nil {
		t.Fatal("expected error")
	}
	if _, statErr := os.Stat(p); statErr == nil {
		t.Fatal("file must not be written on error")
	}
}
