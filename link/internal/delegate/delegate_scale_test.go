package delegate

import "testing"

// Contract 6.2: the delegation socket takes 128 connections by default, env-overridable.
func TestMaxConnsDefaultAndEnv(t *testing.T) {
	t.Setenv(MaxConnsEnv, "")
	if n := (&Server{}).maxConns(); n != 128 {
		t.Fatalf("default = %d, want 128", n)
	}
	t.Setenv(MaxConnsEnv, "300")
	if n := (&Server{}).maxConns(); n != 300 {
		t.Fatalf("env = %d, want 300", n)
	}
	if n := (&Server{MaxConns: 5}).maxConns(); n != 5 {
		t.Fatalf("explicit = %d, want 5", n)
	}
	t.Setenv(MaxConnsEnv, "junk")
	if n := (&Server{}).maxConns(); n != 128 {
		t.Fatalf("bad env = %d, want 128", n)
	}
}
