package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/templates"
)

// fakeRoutines is a stand-in for the Phase 2 routines backend.
type fakeRoutines struct {
	mu      sync.Mutex
	byBot   map[string][]templates.Routine
	created []string // botID|name|enabled=false
}

func (f *fakeRoutines) BotRoutines(_ context.Context, _, botID string) ([]templates.Routine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]templates.Routine{}, f.byBot[botID]...), nil
}

func (f *fakeRoutines) CreateDisabled(_ context.Context, _, botID string, r templates.Routine) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, botID+"|"+r.Name)
	return "rt_" + r.Name, nil
}

func newTemplateHarness(t *testing.T, routines templates.Routines) *botHarness {
	t.Helper()
	t.Setenv("SYNUS_SKILLS_DIR", "../../../agent/overlay/skills")
	raw, err := store.New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	b := &botHarness{t: t, st: raw}
	h := New(Deps{Store: b.st, TokenSecret: testSecret, TemplateRoutines: routines, Publish: func(_ string, e contracts.SyncEvent) {
		b.mu.Lock()
		b.events = append(b.events, e)
		b.mu.Unlock()
	}})
	b.call = func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	return b
}

func TestTemplatesRoundTrip(t *testing.T) {
	fr := &fakeRoutines{byBot: map[string][]templates.Routine{}}
	b := newTemplateHarness(t, fr)
	alice := b.register("alice-tpl@example.com")
	bob := b.register("bob-tpl@example.com")

	// Alice makes a bot with a playbook memory, a private memory and a routine.
	bot := b.must(201, b.call("POST", "/api/bots", alice, map[string]any{
		"name": "Release Buddy", "label": "Eng", "avatar": map[string]any{"shape": "hex", "color": 4},
		"instructions": "You watch releases and summarise them. Email results to alice@example.com.",
	}), "create bot")["bot"].(map[string]any)
	botID := bot["id"].(string)
	ms := b.st.(contracts.MemoryStore)
	uid := userOfTok(t, b, alice)
	for _, m := range []contracts.Memory{
		{UserID: uid, Kind: contracts.MemPreference, Text: "Lead with breaking changes.", Tags: []string{"playbook", "bot:" + botID}, Source: "web"},
		{UserID: uid, Kind: contracts.MemFact, Text: "Alice lives in Lisbon.", Tags: []string{"bot:" + botID}, Source: "web"},
		{UserID: uid, Kind: contracts.MemFact, Text: "Call Alice at +351 912 345 678.", Tags: []string{"playbook", "bot:" + botID}, Source: "web"},
	} {
		if _, _, err := ms.AddMemory(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	fr.byBot[botID] = []templates.Routine{{Name: "Morning check", Prompt: "Check new releases.", Cron: "0 8 * * 1-5", When: "Weekdays at 8:00"}}

	// Export: the email is stripped, the private and phone memories left out.
	exp := b.must(201, b.call("POST", "/api/bots/"+botID+"/template", alice, map[string]any{"skills": []string{"changelog-generator"}, "connectors": []string{"github"}, "category": "Engineering"}), "export")
	tpl := exp["template"].(map[string]any)
	tplID := tpl["id"].(string)
	man := tpl["manifest"].(map[string]any)
	if strings.Contains(man["instructions"].(string), "alice@example.com") {
		t.Fatal("email not stripped")
	}
	if mems := man["memories"].([]any); len(mems) != 1 || mems[0].(map[string]any)["text"] != "Lead with breaking changes." {
		t.Fatalf("memories %v", mems)
	}
	if rs := man["routines"].([]any); len(rs) != 1 {
		t.Fatalf("routines %v", rs)
	}
	if len(exp["stripped"].([]any)) < 2 {
		t.Fatalf("stripped %v", exp["stripped"])
	}
	if tpl["link_id"] != nil {
		t.Fatal("a new template must not be shared yet")
	}

	// Re-export updates the same template.
	again := b.must(201, b.call("POST", "/api/bots/"+botID+"/template", alice, nil), "re-export")
	if again["template"].(map[string]any)["id"] != tplID {
		t.Fatal("re-export made a second template")
	}

	// Link: public read works logged out, other users cannot manage it.
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/"+tplID+"/link", bob, nil), "bob links alice's template")
	ln := b.must(200, b.call("POST", "/api/templates/"+tplID+"/link", alice, nil), "link")
	link := ln["link_id"].(string)
	if !strings.HasSuffix(ln["url"].(string), "/t/"+link) {
		t.Fatalf("url %v", ln["url"])
	}
	if ln2 := b.must(200, b.call("POST", "/api/templates/"+tplID+"/link", alice, nil), "link again"); ln2["link_id"] != link {
		t.Fatal("link changed on second call")
	}
	pub := b.call("GET", "/api/t/"+link, "", nil)
	if pub.Code != 200 || pub.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("public read %d %s", pub.Code, pub.Header())
	}
	dl := b.call("GET", "/t/"+link+"?format=json", "", nil)
	if dl.Code != 200 || !strings.Contains(dl.Header().Get("Content-Disposition"), "release-buddy.synus.json") || !strings.Contains(dl.Body.String(), `"synus.bot/v1"`) {
		t.Fatalf("download %d %s %s", dl.Code, dl.Header(), dl.Body.String())
	}

	// Bob previews and installs from the pasted URL.
	pv := b.must(200, b.call("POST", "/api/templates/preview", bob, map[string]any{"link_id": ln["url"]}), "preview")
	if pv["source"] != "link" || len(pv["connectors"].([]any)) != 1 {
		t.Fatalf("preview %v", pv)
	}
	ins := b.must(201, b.call("POST", "/api/templates/install", bob, map[string]any{"link_id": link}), "install")
	nb := ins["bot"].(map[string]any)
	if nb["name"] != "Release Buddy" || nb["avatar"].(map[string]any)["shape"] != "hex" {
		t.Fatalf("installed bot %v", nb)
	}
	if !strings.Contains(nb["instructions"].(string), "Skills to prefer: changelog-generator") {
		t.Fatalf("skills footer missing: %q", nb["instructions"])
	}
	if ins["memories_added"].(float64) != 1 {
		t.Fatalf("memories_added %v", ins["memories_added"])
	}
	rs := ins["routines"].([]any)
	if len(rs) != 1 || rs[0].(map[string]any)["enabled"] != false || rs[0].(map[string]any)["created"] != true {
		t.Fatalf("routines %v", rs)
	}
	if mc := ins["missing_connectors"].([]any); len(mc) != 1 || mc[0].(map[string]any)["id"] != "github" {
		t.Fatalf("missing %v", mc)
	}
	bobID := userOfTok(t, b, bob)
	got, _ := ms.ListMemories(context.Background(), bobID, contracts.MemoryList{})
	if len(got) != 1 || got[0].Source != templates.MemSourceTemplate || !hasTagT(got[0].Tags, "bot:"+nb["id"].(string)) {
		t.Fatalf("bob memories %+v", got)
	}

	// Bob shares his copy: the skills come back from the footer.
	exp2 := b.must(201, b.call("POST", "/api/bots/"+nb["id"].(string)+"/template", bob, map[string]any{"routines": false}), "bob export")
	m2 := exp2["template"].(map[string]any)["manifest"].(map[string]any)
	if sk := m2["skills"].([]any); len(sk) != 1 || sk[0] != "changelog-generator" {
		t.Fatalf("round-trip skills %v", sk)
	}
	if strings.Contains(m2["instructions"].(string), "Skills to prefer") {
		t.Fatal("footer leaked into the exported instructions")
	}
	if cs := m2["connectors"].([]any); len(cs) != 1 || cs[0] != "github" {
		t.Fatalf("round-trip connectors %v", cs)
	}

	// Revoke: the link dies at once, and a new link is a new id.
	b.must(200, b.call("DELETE", "/api/templates/"+tplID+"/link", alice, nil), "revoke")
	b.wantErr(404, "not_found", b.call("GET", "/api/t/"+link, "", nil), "revoked read")
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/install", bob, map[string]any{"link_id": link}), "install revoked")
	ln3 := b.must(200, b.call("POST", "/api/templates/"+tplID+"/link", alice, nil), "relink")
	if ln3["link_id"] == link {
		t.Fatal("relink reused the revoked id")
	}
	lst := b.must(200, b.call("GET", "/api/templates", alice, nil), "list")["templates"].([]any)
	if len(lst) != 1 {
		t.Fatalf("list %v", lst)
	}
	b.must(200, b.call("DELETE", "/api/templates/"+tplID, alice, nil), "delete")
	b.wantErr(404, "not_found", b.call("GET", "/api/t/"+ln3["link_id"].(string), "", nil), "deleted read")
}

func TestTemplatesExportRefusesSecrets(t *testing.T) {
	b := newTemplateHarness(t, nil)
	tok := b.register("sec-tpl@example.com")
	bot := b.must(201, b.call("POST", "/api/bots", tok, map[string]any{
		"name": "Leaky", "instructions": "Use the key sk-proj-AbCdEfGh1234567890abcdEFGH for every call.",
	}), "create")["bot"].(map[string]any)
	rec := b.call("POST", "/api/bots/"+bot["id"].(string)+"/template", tok, nil)
	b.wantErr(422, "secret_found", rec, "export with a key")
	if !strings.Contains(rec.Body.String(), `"findings"`) || strings.Contains(rec.Body.String(), "sk-proj-") {
		t.Fatalf("body %s", rec.Body.String())
	}
	if l := b.must(200, b.call("GET", "/api/templates", tok, nil), "list")["templates"].([]any); len(l) != 0 {
		t.Fatal("refused export was saved")
	}
}

func TestTemplatesGalleryInstallAndFile(t *testing.T) {
	b := newTemplateHarness(t, nil) // no backend in Deps: the store's own routines are used
	tok := b.register("gal-tpl@example.com")
	g := b.must(200, b.call("GET", "/api/templates/gallery", tok, nil), "gallery")["templates"].([]any)
	if len(g) < 16 {
		t.Fatalf("gallery %d", len(g))
	}
	ins := b.must(201, b.call("POST", "/api/templates/install", tok, map[string]any{"slug": "daily-brief", "name": "Morning Note"}), "install")
	if ins["bot"].(map[string]any)["name"] != "Morning Note" || ins["source"] != "gallery" {
		t.Fatalf("install %v", ins)
	}
	rts := ins["routines"].([]any)
	if len(rts) == 0 {
		t.Fatalf("daily-brief installed without routines: %v", ins)
	}
	for _, r := range rts {
		if r.(map[string]any)["created"] != true || r.(map[string]any)["enabled"] != false {
			t.Fatalf("installed routine must be created and off: %v", r)
		}
	}
	botID := ins["bot"].(map[string]any)["id"].(string)
	got := b.must(200, b.call("GET", "/api/bots/"+botID+"/routines", tok, nil), "routines")["routines"].([]any)
	if len(got) != len(rts) {
		t.Fatalf("bot has %d routines, install reported %d", len(got), len(rts))
	}
	for _, r := range got {
		if r.(map[string]any)["enabled"] != false || r.(map[string]any)["next_run_at"] != nil {
			t.Fatalf("installed routine is scheduled: %v", r)
		}
	}
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/install", tok, map[string]any{"slug": "nope"}), "unknown slug")
	b.wantErr(400, "invalid_request", b.call("POST", "/api/templates/install", tok, map[string]any{"slug": "daily-brief", "link_id": "x"}), "two sources")
	b.wantErr(400, "invalid_template", b.call("POST", "/api/templates/install", tok, map[string]any{"manifest": map[string]any{"format": "x"}}), "bad file")

	// An uploaded file with a planted key and an email: redacted on the way in.
	file := map[string]any{"format": "synus.bot/v1", "name": "Imported", "instructions": "Post with token ghp_0123456789abcdefghijABCDEFGHIJ012345 and cc bob@example.com",
		"memories": []any{map[string]any{"kind": "fact", "text": "Mail me at x@example.com"}}, "skills": []any{"not-a-real-skill"}}
	pv := b.must(200, b.call("POST", "/api/templates/preview", tok, map[string]any{"manifest": file}), "preview file")
	if pv["source"] != "file" || len(pv["stripped"].([]any)) == 0 {
		t.Fatalf("preview %v", pv)
	}
	instr := pv["manifest"].(map[string]any)["instructions"].(string)
	if strings.Contains(instr, "ghp_") || strings.Contains(instr, "bob@example.com") {
		t.Fatalf("not redacted: %q", instr)
	}
	if uk := pv["unknown_skills"].([]any); len(uk) != 1 {
		t.Fatalf("unknown skills %v", uk)
	}
	ins2 := b.must(201, b.call("POST", "/api/templates/install", tok, map[string]any{"manifest": file}), "install file")
	if ins2["memories_added"].(float64) != 0 || strings.Contains(ins2["bot"].(map[string]any)["instructions"].(string), "ghp_") {
		t.Fatalf("install file %v", ins2)
	}

	// Propose (the New bot interview).
	p := b.must(200, b.call("POST", "/api/templates/propose", tok, map[string]any{"job": "Triage my support tickets and draft replies", "when": "weekdays", "apps": []string{"github"}}), "propose")
	pm := p["manifest"].(map[string]any)
	if pm["format"] != "synus.bot/v1" || len(pm["routines"].([]any)) != 1 || p["based_on"] != "support-triage" {
		t.Fatalf("propose %v", p)
	}
	b.wantErr(400, "invalid_template", b.call("POST", "/api/templates/propose", tok, map[string]any{"job": ""}), "empty job")
}

func hasTagT(tags []string, t string) bool {
	for _, x := range tags {
		if x == t {
			return true
		}
	}
	return false
}
