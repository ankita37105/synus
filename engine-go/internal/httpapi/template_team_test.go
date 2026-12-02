package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
)

func TestTemplateTeamShare(t *testing.T) {
	b := newTemplateHarness(t, nil)
	alice := b.register("alice-team@example.com")
	bob := b.register("bob-team@example.com")
	carol := b.register("carol-team@example.com")
	b.verifyEmail("bob-team@example.com")
	b.verifyEmail("carol-team@example.com")

	bot := b.must(201, b.call("POST", "/api/bots", alice, map[string]any{"name": "Team Bot", "instructions": "Be useful."}), "bot")["bot"].(map[string]any)
	tpl := b.must(201, b.call("POST", "/api/bots/"+bot["id"].(string)+"/template", alice, nil), "export")["template"].(map[string]any)
	id := tpl["id"].(string)
	if tpl["visibility"] != nil && tpl["visibility"] != "private" {
		t.Fatalf("new template visibility %v", tpl["visibility"])
	}

	// Nobody sees it yet; unknown / own emails are refused.
	if l := b.must(200, b.call("GET", "/api/templates/shared", bob, nil), "shared")["templates"].([]any); len(l) != 0 {
		t.Fatalf("shared before %v", l)
	}
	// Unknown, own and repeated emails all answer the same 200 (no oracle).
	unknown := b.must(200, b.call("POST", "/api/templates/"+id+"/shares", alice, map[string]any{"email": "nobody@example.com"}), "unknown")
	self := b.must(200, b.call("POST", "/api/templates/"+id+"/shares", alice, map[string]any{"email": "alice-team@example.com"}), "self")
	again := b.must(200, b.call("POST", "/api/templates/"+id+"/shares", alice, map[string]any{"email": "Nobody@example.com "}), "repeat")
	for name, r := range map[string]map[string]any{"unknown": unknown, "self": self, "repeat": again} {
		if r["ok"] != true || r["template"] == nil {
			t.Fatalf("%s response %v", name, r)
		}
	}
	if sw := again["template"].(map[string]any)["shared_with"].([]any); len(sw) != 2 {
		t.Fatalf("shared_with %v", sw)
	}
	b.wantErr(400, "invalid_email", b.call("POST", "/api/templates/"+id+"/shares", alice, map[string]any{"email": "not-an-email"}), "malformed")
	if l := b.must(200, b.call("GET", "/api/templates/shared", alice, nil), "alice shared")["templates"].([]any); len(l) != 0 {
		t.Fatalf("owner sees own %v", l)
	}
	// Setting the list replaces it: pending entries are dropped.
	b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "private"}), "clear")
	// Only the owner can share.
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/"+id+"/shares", bob, map[string]any{"email": "carol-team@example.com"}), "non-owner")

	// Share with Bob (case/space-insensitive exact email).
	got := b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "team", "emails": []string{"  Bob-Team@Example.com "}}), "team")["template"].(map[string]any)
	if got["visibility"] != "team" || len(got["shared_with"].([]any)) != 1 || got["link_id"] != nil {
		t.Fatalf("after team %v", got)
	}
	l := b.must(200, b.call("GET", "/api/templates/shared", bob, nil), "bob shared")["templates"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["id"] != id {
		t.Fatalf("bob list %v", l)
	}
	if l := b.must(200, b.call("GET", "/api/templates/shared", carol, nil), "carol shared")["templates"].([]any); len(l) != 0 {
		t.Fatalf("carol sees %v", l)
	}

	// Bob reviews and installs; Carol cannot.
	pv := b.must(200, b.call("POST", "/api/templates/preview", bob, map[string]any{"shared_id": id}), "preview")
	if pv["source"] != "team" {
		t.Fatalf("preview source %v", pv["source"])
	}
	b.must(201, b.call("POST", "/api/templates/install", bob, map[string]any{"shared_id": id}), "install")
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/install", carol, map[string]any{"shared_id": id}), "carol install")
	b.wantErr(404, "not_found", b.call("GET", "/api/templates/"+id, bob, nil), "bob gets owner view")

	// Switching to link clears the allow-list; revoke works per user.
	b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "link"}), "link")
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/install", bob, map[string]any{"shared_id": id}), "after link")
	b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "team", "emails": []string{"bob-team@example.com"}}), "team again")
	got = b.must(200, b.call("DELETE", "/api/templates/"+id+"/shares/bob-team@example.com", alice, nil), "unshare")["template"].(map[string]any)
	if got["visibility"] != "private" {
		t.Fatalf("after unshare %v", got["visibility"])
	}
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/install", bob, map[string]any{"shared_id": id}), "after revoke")
	b.wantErr(400, "invalid_request", b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "team"}), "team without emails")
}

func TestTemplateTeamSetReplaces(t *testing.T) {
	b := newTemplateHarness(t, nil)
	alice := b.register("alice-set@example.com")
	bob := b.register("bob-set@example.com")
	carol := b.register("carol-set@example.com")
	b.verifyEmail("bob-set@example.com")
	b.verifyEmail("carol-set@example.com")
	bot := b.must(201, b.call("POST", "/api/bots", alice, map[string]any{"name": "Set Bot", "instructions": "Be useful."}), "bot")["bot"].(map[string]any)
	id := b.must(201, b.call("POST", "/api/bots/"+bot["id"].(string)+"/template", alice, nil), "export")["template"].(map[string]any)["id"].(string)
	put := func(emails ...string) map[string]any {
		return b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "team", "emails": emails}), "team")["template"].(map[string]any)
	}
	put("bob-set@example.com")
	got := put("carol-set@example.com") // bob is dropped, carol added
	if sw := got["shared_with"].([]any); len(sw) != 1 || sw[0].(map[string]any)["email"] != "carol-set@example.com" {
		t.Fatalf("shared_with %v", got["shared_with"])
	}
	b.wantErr(404, "not_found", b.call("POST", "/api/templates/install", bob, map[string]any{"shared_id": id}), "bob dropped")
	b.must(201, b.call("POST", "/api/templates/install", carol, map[string]any{"shared_id": id}), "carol install")
	// A malformed email changes nothing.
	b.wantErr(400, "invalid_email", b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "team", "emails": []string{"bob-set@example.com", "bad"}}), "bad")
	if sw := put("carol-set@example.com")["shared_with"].([]any); len(sw) != 1 {
		t.Fatalf("after bad %v", sw)
	}
	// Explicit visibility is exclusive.
	b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "link"}), "link")
	got = b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "private"}), "private")["template"].(map[string]any)
	if got["visibility"] != "private" || len(got["shared_with"].([]any)) != 0 || got["link_id"] != nil {
		t.Fatalf("private %v", got)
	}
}

func TestTemplateTeamShareRateLimit(t *testing.T) {
	b := newTemplateHarness(t, nil)
	alice := b.register("alice-rl@example.com")
	bot := b.must(201, b.call("POST", "/api/bots", alice, map[string]any{"name": "RL Bot", "instructions": "Be useful."}), "bot")["bot"].(map[string]any)
	id := b.must(201, b.call("POST", "/api/bots/"+bot["id"].(string)+"/template", alice, nil), "export")["template"].(map[string]any)["id"].(string)
	limited := false
	for i := 0; i < shareEmailsPerMinute+5 && !limited; i++ {
		resp := b.call("POST", "/api/templates/"+id+"/shares", alice, map[string]any{"email": fmt.Sprintf("probe%d@example.com", i)})
		switch resp.Code {
		case 429:
			limited = true
		case 409: // per-template cap first: clear the list and keep going
			b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "private"}), "clear")
		}
	}
	if !limited {
		t.Fatal("no rate limit after many share additions")
	}
}

// verifyEmail gives the account registered with email a verified security
// email: team shares only reach verified addresses.
func (b *botHarness) verifyEmail(email string) {
	b.t.Helper()
	ctx := context.Background()
	u, _, err := b.st.UserByEmail(ctx, email)
	if err != nil {
		b.t.Fatal(err)
	}
	as, err := b.st.(contracts.AccountSecProvider).AccountSec(ctx)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := as.ASSetPendingEmail(ctx, u.ID, email, time.Now().Unix()); err != nil {
		b.t.Fatal(err)
	}
	if _, err := as.ASVerifyEmail(ctx, u.ID, time.Now().Unix()); err != nil {
		b.t.Fatal(err)
	}
}

// failTplStore wraps the real store and fails chosen template writes, to prove
// PUT /visibility leaves the template unchanged when its second step fails.
type failTplStore struct {
	*store.Store
	failLink   func(linkID string) bool // SetTemplateLink(linkID) fails when true
	failShares bool
}

func (f *failTplStore) SetTemplateLink(ctx context.Context, userID, id, linkID string) (contracts.SavedTemplate, error) {
	if f.failLink != nil && f.failLink(linkID) {
		return contracts.SavedTemplate{}, errors.New("boom: link")
	}
	return f.Store.SetTemplateLink(ctx, userID, id, linkID)
}

func (f *failTplStore) SetTemplateShares(ctx context.Context, ownerID, templateID string, emails []string) error {
	if f.failShares {
		return errors.New("boom: shares")
	}
	return f.Store.SetTemplateShares(ctx, ownerID, templateID, emails)
}

func newFailTplHarness(t *testing.T) (*botHarness, *failTplStore) {
	t.Helper()
	t.Setenv("SYNUS_SKILLS_DIR", "../../../agent/overlay/skills")
	raw, err := store.New(t.TempDir(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	fs := &failTplStore{Store: raw.(*store.Store)}
	b := &botHarness{t: t, st: fs}
	h := New(Deps{Store: fs, TokenSecret: testSecret})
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
	return b, fs
}

func TestTemplateVisibilityFailureChangesNothing(t *testing.T) {
	b, fs := newFailTplHarness(t)
	alice := b.register("alice-fail@example.com")
	bot := b.must(201, b.call("POST", "/api/bots", alice, map[string]any{"name": "Fail Bot", "instructions": "Be useful."}), "bot")["bot"].(map[string]any)
	id := b.must(201, b.call("POST", "/api/bots/"+bot["id"].(string)+"/template", alice, nil), "export")["template"].(map[string]any)["id"].(string)
	vis := func(body map[string]any) *httptest.ResponseRecorder {
		return b.call("PUT", "/api/templates/"+id+"/visibility", alice, body)
	}
	state := func() (string, []any) {
		tpl := b.must(200, b.call("GET", "/api/templates/"+id, alice, nil), "get")
		if m, ok := tpl["template"].(map[string]any); ok {
			tpl = m
		}
		link, _ := tpl["link_id"].(string)
		sw, _ := tpl["shared_with"].([]any)
		return link, sw
	}

	// 1. Link step fails while going to "link" from a team share: the allow-list survives.
	b.must(200, vis(map[string]any{"visibility": "team", "emails": []string{"bob-fail@example.com"}}), "team")
	fs.failLink = func(string) bool { return true }
	if rec := vis(map[string]any{"visibility": "link"}); rec.Code < 400 {
		t.Fatalf("link failure answered %d", rec.Code)
	}
	if link, sw := state(); link != "" || len(sw) != 1 {
		t.Fatalf("after failed link: link=%q shares=%v", link, sw)
	}
	fs.failLink = nil

	// 2. Shares step fails after minting a link: the new link is rolled back.
	fs.failShares = true
	if rec := vis(map[string]any{"visibility": "link"}); rec.Code < 400 {
		t.Fatalf("shares failure answered %d", rec.Code)
	}
	if link, sw := state(); link != "" || len(sw) != 1 {
		t.Fatalf("after failed shares (link): link=%q shares=%v", link, sw)
	}
	fs.failShares = false

	// 3. Going private from link: revoke is rolled back when the shares step fails.
	b.must(200, vis(map[string]any{"visibility": "link"}), "link")
	linkBefore, _ := state()
	if linkBefore == "" {
		t.Fatal("no link minted")
	}
	fs.failShares = true
	if rec := vis(map[string]any{"visibility": "private"}); rec.Code < 400 {
		t.Fatalf("shares failure answered %d", rec.Code)
	}
	if link, _ := state(); link != linkBefore {
		t.Fatalf("link after failed private = %q, want %q", link, linkBefore)
	}
	fs.failShares = false

	// 4. Revoking the link fails: the allow-list is not rewritten.
	fs.failLink = func(l string) bool { return l == "" }
	if rec := vis(map[string]any{"visibility": "team", "emails": []string{"carol-fail@example.com"}}); rec.Code < 400 {
		t.Fatalf("revoke failure answered %d", rec.Code)
	}
	fs.failLink = nil
	if link, sw := state(); link != linkBefore || len(sw) != 0 {
		t.Fatalf("after failed revoke: link=%q shares=%v", link, sw)
	}
}

func TestSharedTemplatesListOmitsManifest(t *testing.T) {
	b := newTemplateHarness(t, nil)
	alice := b.register("alice-sum@example.com")
	bob := b.register("bob-sum@example.com")
	b.verifyEmail("bob-sum@example.com")
	bot := b.must(201, b.call("POST", "/api/bots", alice, map[string]any{"name": "Sum Bot", "instructions": "Top secret playbook words."}), "bot")["bot"].(map[string]any)
	id := b.must(201, b.call("POST", "/api/bots/"+bot["id"].(string)+"/template", alice, nil), "export")["template"].(map[string]any)["id"].(string)
	b.must(200, b.call("PUT", "/api/templates/"+id+"/visibility", alice, map[string]any{"visibility": "team", "emails": []string{"bob-sum@example.com"}}), "team")
	rec := b.call("GET", "/api/templates/shared", bob, nil)
	if rec.Code != 200 {
		t.Fatalf("shared: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Top secret playbook") || strings.Contains(rec.Body.String(), "instructions") {
		t.Fatalf("shared list leaks the manifest: %s", rec.Body.String())
	}
	l := decode(t, rec)["templates"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["name"] == "" || l[0].(map[string]any)["manifest"] == nil {
		t.Fatalf("shared list = %v", l)
	}
}
