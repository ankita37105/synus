package main

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestResolveTokenSecret(t *testing.T) {
	good := base64.StdEncoding.EncodeToString(make([]byte, 32))
	cases := []struct {
		name, in string
		wantErr  bool
		wantLen  int
	}{
		{"empty", "", true, 0},
		{"whitespace", "   ", true, 0},
		{"short base64", base64.StdEncoding.EncodeToString(make([]byte, 16)), true, 0},
		{"short verbatim", "hunter2", true, 0},
		{"32 byte base64", good, false, 32},
		{"32 byte raw base64", base64.RawStdEncoding.EncodeToString(make([]byte, 33)), false, 33},
		{"long verbatim", strings.Repeat("z", 40) + "!", false, 41},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := resolveTokenSecret(c.in)
			if c.wantErr {
				if err == nil || !strings.Contains(err.Error(), "SYNUS_TOKEN_SECRET") {
					t.Fatalf("want SYNUS_TOKEN_SECRET error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != c.wantLen {
				t.Fatalf("len=%d want %d", len(got), c.wantLen)
			}
		})
	}
}

func TestResolveMasterKey(t *testing.T) {
	tok := make([]byte, 32)
	if _, err := resolveMasterKey(base64.StdEncoding.EncodeToString(make([]byte, 31)), tok); err == nil || !strings.Contains(err.Error(), "SYNUS_MASTER_KEY") {
		t.Fatalf("31-byte key accepted: %v", err)
	}
	if _, err := resolveMasterKey("short", tok); err == nil {
		t.Fatal("short verbatim key accepted")
	}
	got, err := resolveMasterKey(base64.StdEncoding.EncodeToString(make([]byte, 32)), tok)
	if err != nil || len(got) != 32 {
		t.Fatalf("32-byte key: len=%d err=%v", len(got), err)
	}
	// Unset: derived from the token secret, deterministic, distinct from it.
	d1, err := resolveMasterKey("", tok)
	if err != nil || len(d1) != 32 {
		t.Fatalf("derived: len=%d err=%v", len(d1), err)
	}
	d2, _ := resolveMasterKey("", tok)
	if string(d1) != string(d2) || string(d1) == string(tok) {
		t.Fatal("derived key not deterministic or equals token secret")
	}
	if _, err := resolveMasterKey("", nil); err == nil {
		t.Fatal("empty key with no token secret accepted")
	}
}
