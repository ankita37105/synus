package pg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/httpapi/accountstore"
)

func TestLikeEscape(t *testing.T) {
	cases := map[string]string{
		"Bob":   `%bob%`,
		"a%b":   `%a\%b%`,
		"a_b":   `%a\_b%`,
		`a\b`:   `%a\\b%`,
		"MIXED": `%mixed%`,
	}
	for in, want := range cases {
		if got := likeEscape(in); got != want {
			t.Errorf("likeEscape(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAccounts_Sessions(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, b := mkUser(t, s, "a@example.com"), mkUser(t, s, "b@example.com")
	now := time.Now().UTC().Truncate(time.Second)

	mk := func(id, uid string, age time.Duration) accountstore.Session {
		return accountstore.Session{ID: id, UserID: uid, UserAgent: "ua", CreatedAt: now.Add(-age), LastSeen: now.Add(-age)}
	}
	for i, id := range []string{"s1", "s2", "s3"} {
		if err := s.CreateSession(ctx, mk(id, a.ID, time.Duration(3-i)*time.Minute), 2, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListSessions(ctx, a.ID)
	if err != nil || len(got) != 2 || got[0].ID != "s3" || got[1].ID != "s2" {
		t.Fatalf("maxPerUser prune: %+v err=%v", got, err)
	}
	// Expired sessions are pruned on the next create.
	if err := s.CreateSession(ctx, mk("old", a.ID, 48*time.Hour), 10, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LookupSession(ctx, "old"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("expired-on-insert session must be pruned: %v", err)
	}
	if err := s.CreateSession(ctx, mk("x", "no-such-user", 0), 5, now); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}

	se, fl, err := s.LookupSession(ctx, "s3")
	if err != nil || se.UserID != a.ID || fl.IsAdmin || fl.Suspended {
		t.Fatalf("lookup: %+v %+v %v", se, fl, err)
	}
	later := now.Add(time.Minute)
	if err := s.TouchSession(ctx, "s3", later); err != nil {
		t.Fatal(err)
	}
	if se, _, _ := s.LookupSession(ctx, "s3"); !se.LastSeen.Equal(later) {
		t.Fatalf("touch: %v", se.LastSeen)
	}

	// Cross-user delete must not work.
	if err := s.DeleteSession(ctx, b.ID, "s3"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B deleted A's session: %v", err)
	}
	if err := s.DeleteSession(ctx, a.ID, "s3"); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteUserSessions(ctx, a.ID, "")
	if err != nil || n != 1 {
		t.Fatalf("delete all: n=%d err=%v", n, err)
	}
	_ = s.CreateSession(ctx, mk("k1", a.ID, 0), 10, now.Add(-time.Hour))
	_ = s.CreateSession(ctx, mk("k2", a.ID, 0), 10, now.Add(-time.Hour))
	if n, _ := s.DeleteUserSessions(ctx, a.ID, "k1"); n != 1 {
		t.Fatalf("except: n=%d", n)
	}
	if _, _, err := s.LookupSession(ctx, "k1"); err != nil {
		t.Fatalf("excepted session gone: %v", err)
	}
}

func TestAccounts_PasswordFlagsAdmin(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	first := mkUser(t, s, "first@example.com")
	second := mkUser(t, s, "second@example.com")

	if h, err := s.PasswordHash(ctx, first.ID); err != nil || h != "hash" {
		t.Fatalf("PasswordHash = %q, %v", h, err)
	}
	if err := s.SetPasswordHash(ctx, first.ID, "new"); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.PasswordHash(ctx, first.ID); h != "new" {
		t.Fatalf("hash = %q", h)
	}
	if err := s.SetPasswordHash(ctx, "ghost", "x"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
	if _, err := s.PasswordHash(ctx, "ghost"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}

	ok, err := s.BootstrapAdmin(ctx)
	if err != nil || !ok {
		t.Fatalf("bootstrap = %v, %v", ok, err)
	}
	if fl, _ := s.UserFlags(ctx, first.ID); !fl.IsAdmin {
		t.Fatal("oldest user must be admin")
	}
	if fl, _ := s.UserFlags(ctx, second.ID); fl.IsAdmin {
		t.Fatal("second user must not be admin")
	}
	if ok, _ := s.BootstrapAdmin(ctx); ok {
		t.Fatal("must never promote twice")
	}
	// Deleting the admin must not let the next user be promoted.
	if err := s.DeleteUserData(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.BootstrapAdmin(ctx); ok {
		t.Fatal("re-promotion after the admin deleted their account")
	}

	if err := s.SetSuspended(ctx, second.ID, true); err != nil {
		t.Fatal(err)
	}
	if fl, _ := s.UserFlags(ctx, second.ID); !fl.Suspended {
		t.Fatal("not suspended")
	}
	if err := s.CreateSession(ctx, accountstore.Session{ID: "sx", UserID: second.ID, CreatedAt: time.Now(), LastSeen: time.Now()}, 5, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, fl, _ := s.LookupSession(ctx, "sx"); !fl.Suspended {
		t.Fatal("LookupSession must report suspension")
	}
	if err := s.SetSuspended(ctx, second.ID, false); err != nil {
		t.Fatal(err)
	}
	if fl, _ := s.UserFlags(ctx, second.ID); fl.Suspended {
		t.Fatal("still suspended")
	}
	if err := s.SetSuspended(ctx, "ghost", true); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
}

func TestAccounts_AdminQueriesAndDelete(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a := mkUser(t, s, "alice@example.com")
	b := mkUser(t, s, "bob_100%@example.com")
	if _, err := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n1", Status: contracts.NodeStatusOnline}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNode(ctx, contracts.Node{UserID: a.ID, Name: "n2", Status: contracts.NodeStatusOffline}); err != nil {
		t.Fatal(err)
	}
	_ = s.SetSuspended(ctx, b.ID, true)

	st, err := s.AdminStats(ctx, time.Now().Add(-time.Hour))
	if err != nil || st.Users != 2 || st.SuspendedUsers != 1 || st.NodesTotal != 2 || st.NodesOnline != 1 {
		t.Fatalf("stats = %+v, %v", st, err)
	}

	list, total, err := s.AdminListUsers(ctx, "", 10, 0)
	if err != nil || total != 2 || len(list) != 2 {
		t.Fatalf("list = %d/%d, %v", len(list), total, err)
	}
	// Wildcards are literal: "_100%" matches only bob.
	list, total, err = s.AdminListUsers(ctx, "_100%", 10, 0)
	if err != nil || total != 1 || len(list) != 1 || list[0].ID != b.ID || !list[0].Suspended {
		t.Fatalf("escaped search = %+v total=%d err=%v", list, total, err)
	}
	if list, total, _ := s.AdminListUsers(ctx, "ALICE", 10, 0); total != 1 || list[0].Nodes != 2 {
		t.Fatalf("case-insensitive search = %+v total=%d", list, total)
	}
	if u, err := s.AdminGetUser(ctx, a.ID); err != nil || u.Nodes != 2 || u.Email != a.Email {
		t.Fatalf("get = %+v, %v", u, err)
	}
	if _, err := s.AdminGetUser(ctx, "ghost"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}

	// DeleteUserData wipes everything the user owns, including audit rows.
	_ = s.LogAudit(ctx, AuditEntry{UserID: a.ID, Actor: "user", Action: "login"})
	_ = s.CreateSession(ctx, accountstore.Session{ID: "sa", UserID: a.ID, CreatedAt: time.Now(), LastSeen: time.Now()}, 5, time.Now().Add(-time.Hour))
	if err := s.DeleteUserData(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM nodes WHERE user_id = $1`,
		`SELECT COUNT(*) FROM sessions WHERE user_id = $1`,
		`SELECT COUNT(*) FROM audit_log WHERE user_id = $1`,
		`SELECT COUNT(*) FROM user_counters WHERE user_id = $1`,
	} {
		var n int
		if err := s.pool.QueryRow(ctx, q, a.ID).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s -> %d, %v", q, n, err)
		}
	}
	if err := s.DeleteUserData(ctx, a.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := s.UserByID(ctx, b.ID); err != nil {
		t.Fatalf("other user affected: %v", err)
	}
}

func TestAccounts_Announcements(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	a, err := s.CreateAnnouncement(ctx, accountstore.Announcement{Title: "t1", Body: "b", Level: accountstore.LevelInfo, Active: true, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute)})
	if err != nil || a.ID == "" {
		t.Fatalf("create: %+v %v", a, err)
	}
	b, _ := s.CreateAnnouncement(ctx, accountstore.Announcement{Title: "t2", Body: "b", Level: accountstore.LevelWarn, Active: false, CreatedAt: now, UpdatedAt: now})

	all, _ := s.ListAnnouncements(ctx, false)
	if len(all) != 2 || all[0].ID != b.ID {
		t.Fatalf("newest first: %+v", all)
	}
	if act, _ := s.ListAnnouncements(ctx, true); len(act) != 1 || act[0].ID != a.ID {
		t.Fatalf("activeOnly: %+v", act)
	}

	title, active := "renamed", false
	up, err := s.UpdateAnnouncement(ctx, a.ID, accountstore.AnnouncementPatch{Title: &title, Active: &active}, now.Add(time.Minute))
	if err != nil || up.Title != "renamed" || up.Active || up.Body != "b" || !up.UpdatedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("update: %+v %v", up, err)
	}
	if _, err := s.UpdateAnnouncement(ctx, "ghost", accountstore.AnnouncementPatch{}, now); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("ghost update: %v", err)
	}
	if err := s.DeleteAnnouncement(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAnnouncement(ctx, a.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}
