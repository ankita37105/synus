package envelope

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseModelAndEnv(t *testing.T) {
	e, err := Parse([]byte(`{"v":1,"id":"s_1","kind":"model","provider":"openai","default_model":"gpt-5","value":" sk-1 ","ts":10}`), "s_1", "model")
	if err != nil || e.APIKey != "sk-1" || e.Provider != "openai" || e.DefaultModel != "gpt-5" || e.TS != 10 {
		t.Fatalf("%v %+v", err, e)
	}
	e, err = Parse([]byte(`{"v":1,"id":"e-1","kind":"env","site_url":"https://x.com","value":{"username":"u","password":"p","extra":"x"},"ts":5}`), "e-1", "env")
	if err != nil || e.Creds == nil || e.Creds.Password != "p" || e.SiteURL != "https://x.com" {
		t.Fatalf("%v %+v", err, e)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]struct{ pt, id, kind string }{
		"bare key (legacy)":       {`sk-live-123`, "a", "model"},
		"json string":             {`"sk-live"`, "a", "model"},
		"wrong version":           {`{"v":2,"id":"a","kind":"model","provider":"openai","value":"k","ts":1}`, "a", "model"},
		"id mismatch":             {`{"v":1,"id":"b","kind":"model","provider":"openai","value":"k","ts":1}`, "a", "model"},
		"kind mismatch":           {`{"v":1,"id":"a","kind":"env","value":{"username":"u"},"ts":1}`, "a", "model"},
		"bad id chars":            {`{"v":1,"id":"a/b","kind":"model","provider":"openai","value":"k","ts":1}`, "a/b", "model"},
		"id too long":             {`{"v":1,"id":"` + strings.Repeat("a", 65) + `","kind":"model","provider":"openai","value":"k","ts":1}`, strings.Repeat("a", 65), "model"},
		"no ts":                   {`{"v":1,"id":"a","kind":"model","provider":"openai","value":"k"}`, "a", "model"},
		"model value object":      {`{"v":1,"id":"a","kind":"model","provider":"openai","value":{"k":1},"ts":1}`, "a", "model"},
		"model no provider":       {`{"v":1,"id":"a","kind":"model","value":"k","ts":1}`, "a", "model"},
		"env value string":        {`{"v":1,"id":"a","kind":"env","value":"pw","ts":1}`, "a", "env"},
		"env value null":          {`{"v":1,"id":"a","kind":"env","value":null,"ts":1}`, "a", "env"},
		"newline in base_url":     {`{"v":1,"id":"a","kind":"model","provider":"custom","base_url":"https://x\nY: z","value":"k","ts":1}`, "a", "model"},
		"trailing data":           {`{"v":1,"id":"a","kind":"model","provider":"openai","value":"k","ts":1}{}`, "a", "model"},
		"unknown kind both sides": {`{"v":1,"id":"a","kind":"ssh","value":"k","ts":1}`, "a", "ssh"},
	}
	for name, c := range cases {
		if _, err := Parse([]byte(c.pt), c.id, c.kind); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.json")
	r := &Replay{Path: path}
	e := &Envelope{ID: "a", Kind: "model", TS: 100}
	if err := r.Check(e); err != nil {
		t.Fatal(err)
	}
	if err := r.Accept(e); err != nil {
		t.Fatal(err)
	}
	// Same ts again (re-delivery) is fine; newer is fine; older is a replay.
	if err := r.Check(&Envelope{ID: "a", TS: 100}); err != nil {
		t.Fatal(err)
	}
	if err := r.Check(&Envelope{ID: "a", TS: 99}); !errors.Is(err, ErrReplay) {
		t.Fatalf("older accepted: %v", err)
	}
	if err := r.Accept(&Envelope{ID: "a", Kind: "model", TS: 150}); err != nil {
		t.Fatal(err)
	}
	// Persisted across restarts.
	r2 := &Replay{Path: path}
	if err := r2.Check(&Envelope{ID: "a", TS: 120}); !errors.Is(err, ErrReplay) {
		t.Fatalf("state not persisted: %v", err)
	}
	if r2.Kind("a") != "model" {
		t.Fatal("kind not recorded")
	}
	// After a delete the last envelope cannot be replayed to resurrect the secret...
	if err := r2.Deleted("a"); err != nil {
		t.Fatal(err)
	}
	if err := r2.Check(&Envelope{ID: "a", TS: 150}); !errors.Is(err, ErrReplay) {
		t.Fatalf("resurrection accepted: %v", err)
	}
	// ...but a genuinely new envelope from the browser is.
	if err := r2.Check(&Envelope{ID: "a", TS: 151}); err != nil {
		t.Fatal(err)
	}
	if r2.Kind("a") != "" {
		t.Fatal("deleted secret still has a kind")
	}
}
