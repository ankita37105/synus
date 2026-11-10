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
				if err == nil || !strings.Contains(err.Error(), "NX_TOKEN_SECRET") {
					t.Fatalf("want NX_TOKEN_SECRET error, got %v", err)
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
	if _, err := resolveMasterKey(""); err == nil {
		t.Fatal("empty key accepted")
	}
	if _, err := resolveMasterKey(base64.StdEncoding.EncodeToString(make([]byte, 31))); err == nil || !strings.Contains(err.Error(), "NX_MASTER_KEY") {
		t.Fatalf("31-byte key accepted: %v", err)
	}
	if _, err := resolveMasterKey("short"); err == nil {
		t.Fatal("short verbatim key accepted")
	}
	got, err := resolveMasterKey(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil || len(got) != 32 {
		t.Fatalf("32-byte key: len=%d err=%v", len(got), err)
	}
}
