package storetest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// TemplatesStore is what the templates suite needs.
type TemplatesStore interface {
	contracts.Store
	contracts.TemplateStore
}

// RunTemplates runs the bot templates suite against st.
func RunTemplates(t *testing.T, st TemplatesStore) {
	var seq int
	var mu sync.Mutex
	user := func(t *testing.T) string {
		t.Helper()
		mu.Lock()
		seq++
		n := seq
		mu.Unlock()
		u, err := st.CreateUser(context.Background(), fmt.Sprintf("tpl%d-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	t.Run("TemplatesCRUD", func(t *testing.T) { templatesCRUD(t, st, user(t), user(t)) })
	t.Run("TemplateLinks", func(t *testing.T) { templateLinks(t, st, user(t), user(t)) })
	t.Run("TemplateShares", func(t *testing.T) { templateShares(t, st, user(t), user(t)) })
	t.Run("TemplateInstalls", func(t *testing.T) { templateInstalls(t, st, user(t), user(t)) })
}

func isNotFound(err error) bool { return errors.Is(err, contracts.ErrNotFound) }

func templatesCRUD(t *testing.T, st TemplatesStore, a, b string) {
	ctx := context.Background()
	if l, err := st.ListTemplates(ctx, a); err != nil || l == nil || len(l) != 0 {
		t.Fatalf("fresh list = %#v %v", l, err)
	}
	manifest := []byte("{\"format\":\"synus.bot/v1\",\n \"name\":\"Zoë \\\"Q\\\"\",  \"x\":[1,2]}")
	t1, err := st.CreateTemplate(ctx, contracts.SavedTemplate{UserID: a, BotID: "bot1", Name: "One", Manifest: manifest, LinkID: "ignored"})
	if err != nil {
		t.Fatal(err)
	}
	if t1.ID == "" || t1.UserID != a || t1.BotID != "bot1" || t1.Name != "One" || t1.LinkID != "" ||
		t1.LinkCreatedAt != nil || t1.CreatedAt.IsZero() || t1.UpdatedAt.IsZero() {
		t.Fatalf("created = %+v", t1)
	}
	if _, err := st.TemplateByLink(ctx, "ignored"); !isNotFound(err) {
		t.Fatalf("CreateTemplate must ignore LinkID, got %v", err)
	}
	time.Sleep(1100 * time.Millisecond) // timestamps are whole seconds
	t2, err := st.CreateTemplate(ctx, contracts.SavedTemplate{UserID: a, Name: "Two", Manifest: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	t3, err := st.CreateTemplate(ctx, contracts.SavedTemplate{UserID: a, Name: "Three", Manifest: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetTemplate(ctx, a, t1.ID)
	if err != nil || !reflect.DeepEqual(got.Manifest, manifest) || got.Name != "One" || got.BotID != "bot1" {
		t.Fatalf("get = %+v %v", got, err)
	}
	l, err := st.ListTemplates(ctx, a)
	if err != nil || len(l) != 3 || l[0].ID != t3.ID || l[1].ID != t2.ID || l[2].ID != t1.ID {
		t.Fatalf("list order = %+v %v", l, err)
	}

	// Owner scoping.
	if _, err := st.GetTemplate(ctx, b, t1.ID); !isNotFound(err) {
		t.Fatalf("other user get = %v", err)
	}
	if _, err := st.UpdateTemplateManifest(ctx, b, t1.ID, "x", []byte(`{}`)); !isNotFound(err) {
		t.Fatalf("other user update = %v", err)
	}
	if _, err := st.SetTemplateLink(ctx, b, t1.ID, "lk-other"); !isNotFound(err) {
		t.Fatalf("other user link = %v", err)
	}
	if err := st.DeleteTemplate(ctx, b, t1.ID); !isNotFound(err) {
		t.Fatalf("other user delete = %v", err)
	}
	if l, _ := st.ListTemplates(ctx, b); len(l) != 0 {
		t.Fatalf("other user list = %+v", l)
	}

	// Update.
	nm := []byte(`{"format":"synus.bot/v1","name":"Renamed"}`)
	up, err := st.UpdateTemplateManifest(ctx, a, t1.ID, "Renamed", nm)
	if err != nil || up.Name != "Renamed" || !reflect.DeepEqual(up.Manifest, nm) || up.ID != t1.ID || up.BotID != "bot1" {
		t.Fatalf("update = %+v %v", up, err)
	}
	if g, _ := st.GetTemplate(ctx, a, t1.ID); !reflect.DeepEqual(g.Manifest, nm) {
		t.Fatalf("update not persisted: %s", g.Manifest)
	}
	if _, err := st.UpdateTemplateManifest(ctx, a, "nope", "x", nm); !isNotFound(err) {
		t.Fatalf("update missing = %v", err)
	}

	// Delete.
	if err := st.DeleteTemplate(ctx, a, t2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetTemplate(ctx, a, t2.ID); !isNotFound(err) {
		t.Fatalf("get deleted = %v", err)
	}
	if err := st.DeleteTemplate(ctx, a, t2.ID); !isNotFound(err) {
		t.Fatalf("delete twice = %v", err)
	}
	if l, _ := st.ListTemplates(ctx, a); len(l) != 2 {
		t.Fatalf("list after delete = %d", len(l))
	}
}

func templateLinks(t *testing.T, st TemplatesStore, a, b string) {
	ctx := context.Background()
	suffix := fmt.Sprint(time.Now().UnixNano())
	l1, l2, l3 := "lk1-"+suffix, "lk2-"+suffix, "lk3-"+suffix
	m := []byte(`{"format":"synus.bot/v1","name":"Shared"}`)
	t1, err := st.CreateTemplate(ctx, contracts.SavedTemplate{UserID: a, Name: "Shared", Manifest: m})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := st.CreateTemplate(ctx, contracts.SavedTemplate{UserID: b, Name: "Other", Manifest: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TemplateByLink(ctx, ""); !isNotFound(err) {
		t.Fatalf("empty link = %v", err)
	}
	if _, err := st.TemplateByLink(ctx, l1); !isNotFound(err) {
		t.Fatalf("unknown link = %v", err)
	}
	s1, err := st.SetTemplateLink(ctx, a, t1.ID, l1)
	if err != nil || s1.LinkID != l1 || s1.LinkCreatedAt == nil || s1.LinkCreatedAt.IsZero() {
		t.Fatalf("set link = %+v %v", s1, err)
	}
	pub, err := st.TemplateByLink(ctx, l1)
	if err != nil || pub.ID != t1.ID || pub.UserID != a || !reflect.DeepEqual(pub.Manifest, m) {
		t.Fatalf("by link = %+v %v", pub, err)
	}
	// A link id used by another template conflicts.
	if _, err := st.SetTemplateLink(ctx, b, t2.ID, l1); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("duplicate link = %v", err)
	}
	if g, _ := st.GetTemplate(ctx, b, t2.ID); g.LinkID != "" {
		t.Fatalf("failed link changed the template: %+v", g)
	}
	// Revoke.
	r, err := st.SetTemplateLink(ctx, a, t1.ID, "")
	if err != nil || r.LinkID != "" || r.LinkCreatedAt != nil {
		t.Fatalf("revoke = %+v %v", r, err)
	}
	if _, err := st.TemplateByLink(ctx, l1); !isNotFound(err) {
		t.Fatalf("revoked link = %v", err)
	}
	// A new link works, and the old id stays dead.
	if _, err := st.SetTemplateLink(ctx, a, t1.ID, l2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TemplateByLink(ctx, l1); !isNotFound(err) {
		t.Fatalf("old link came back = %v", err)
	}
	if pub, err := st.TemplateByLink(ctx, l2); err != nil || pub.ID != t1.ID {
		t.Fatalf("new link = %+v %v", pub, err)
	}
	// Revoking twice is fine; deleting the template kills the link.
	if _, err := st.SetTemplateLink(ctx, a, t1.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetTemplateLink(ctx, a, t1.ID, ""); err != nil {
		t.Fatalf("revoke twice = %v", err)
	}
	if _, err := st.SetTemplateLink(ctx, a, t1.ID, l3); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteTemplate(ctx, a, t1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TemplateByLink(ctx, l3); !isNotFound(err) {
		t.Fatalf("link of deleted template = %v", err)
	}
	if _, err := st.SetTemplateLink(ctx, a, "missing", l3); !isNotFound(err) {
		t.Fatalf("link of missing template = %v", err)
	}
}

func templateInstalls(t *testing.T, st TemplatesStore, a, b string) {
	ctx := context.Background()
	if l, err := st.ListTemplateInstalls(ctx, a, ""); err != nil || l == nil || len(l) != 0 {
		t.Fatalf("fresh installs = %#v %v", l, err)
	}
	routines := []byte(`[{"name":"Daily","cron":"0 9 * * *"}]`)
	i1, err := st.AddTemplateInstall(ctx, contracts.TemplateInstall{
		UserID: a, BotID: "botA", Source: contracts.TemplateSourceGallery, Ref: "researcher", Name: "Researcher",
		Skills: []string{"web", "pdf"}, Connectors: []string{"gmail"}, Routines: routines,
	})
	if err != nil || i1.ID == "" || i1.CreatedAt.IsZero() {
		t.Fatalf("add = %+v %v", i1, err)
	}
	time.Sleep(1100 * time.Millisecond)
	i2, err := st.AddTemplateInstall(ctx, contracts.TemplateInstall{
		UserID: a, BotID: "botB", Source: contracts.TemplateSourceFile, Name: "Plain",
	})
	if err != nil {
		t.Fatal(err)
	}
	i3, err := st.AddTemplateInstall(ctx, contracts.TemplateInstall{
		UserID: a, BotID: "botA", Source: contracts.TemplateSourceLink, Ref: "lk", Name: "Again",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddTemplateInstall(ctx, contracts.TemplateInstall{UserID: b, BotID: "botA", Source: contracts.TemplateSourceChat, Name: "Bs"}); err != nil {
		t.Fatal(err)
	}

	all, err := st.ListTemplateInstalls(ctx, a, "")
	if err != nil || len(all) != 3 || all[0].ID != i3.ID || all[1].ID != i2.ID || all[2].ID != i1.ID {
		t.Fatalf("all installs = %+v %v", all, err)
	}
	g := all[2]
	if g.UserID != a || g.BotID != "botA" || g.Source != contracts.TemplateSourceGallery || g.Ref != "researcher" || g.Name != "Researcher" ||
		!reflect.DeepEqual(g.Skills, []string{"web", "pdf"}) || !reflect.DeepEqual(g.Connectors, []string{"gmail"}) ||
		string(g.Routines) != string(routines) || g.CreatedAt.IsZero() {
		t.Fatalf("round trip = %+v", g)
	}
	if e := all[1]; e.Skills == nil || len(e.Skills) != 0 || e.Connectors == nil || len(e.Connectors) != 0 {
		t.Fatalf("empty lists must be empty slices: %#v %#v", e.Skills, e.Connectors)
	}
	byBot, err := st.ListTemplateInstalls(ctx, a, "botA")
	if err != nil || len(byBot) != 2 || byBot[0].ID != i3.ID || byBot[1].ID != i1.ID {
		t.Fatalf("by bot = %+v %v", byBot, err)
	}
	if l, _ := st.ListTemplateInstalls(ctx, a, "nobot"); len(l) != 0 {
		t.Fatalf("unknown bot = %+v", l)
	}
	if l, _ := st.ListTemplateInstalls(ctx, b, ""); len(l) != 1 || l[0].Name != "Bs" {
		t.Fatalf("owner scoping = %+v", l)
	}
}
