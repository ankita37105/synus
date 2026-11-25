package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// BoardTestStore is what the board suite needs.
type BoardTestStore interface {
	contracts.Store
	contracts.BotStore
	contracts.BoardStore
	contracts.BriefStore
	contracts.UserSettingsStore
}

// RunBoard runs the Phase 6 board and brief-settings suite against st.
func RunBoard(t *testing.T, st BoardTestStore) {
	n := 0
	user := func(t *testing.T) string {
		t.Helper()
		n++
		u, err := st.CreateUser(context.Background(), fmt.Sprintf("board%d-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	t.Run("BoardCRUD", func(t *testing.T) { boardCRUD(t, st, user(t), user(t)) })
	t.Run("BoardOrderAndFilters", func(t *testing.T) { boardOrder(t, st, user(t)) })
	t.Run("BoardPatch", func(t *testing.T) { boardPatch(t, st, user(t)) })
	t.Run("BoardDelete", func(t *testing.T) { boardDelete(t, st, user(t), user(t)) })
	t.Run("InboxDismissed", func(t *testing.T) { inboxDismissed(t, st, user(t), user(t)) })
	t.Run("BriefSettings", func(t *testing.T) { briefSettings(t, st, user(t), user(t)) })
	t.Run("BriefUsers", func(t *testing.T) { briefUsers(t, st, user(t), user(t), user(t)) })
}

func mustItem(t *testing.T, st BoardTestStore, it contracts.BoardItem) contracts.BoardItem {
	t.Helper()
	out, err := st.CreateBoardItem(context.Background(), it)
	if err != nil {
		t.Fatalf("CreateBoardItem(%q): %v", it.Title, err)
	}
	return out
}

func titles(items []contracts.BoardItem) string {
	var s []string
	for _, it := range items {
		s = append(s, it.Title)
	}
	return strings.Join(s, ",")
}

func boardCRUD(t *testing.T, st BoardTestStore, a, b string) {
	ctx := context.Background()
	it := mustItem(t, st, contracts.BoardItem{UserID: a, BoardID: "p1", Title: "  write docs  ", Ref: "task:1"})
	if it.ID == "" || it.Status != contracts.BoardTodo || it.Title != "write docs" || it.Sort == 0 ||
		it.CreatedAt.IsZero() || it.UpdatedAt.IsZero() || it.Ref != "task:1" {
		t.Fatalf("created = %+v", it)
	}
	got, err := st.GetBoardItem(ctx, a, it.ID)
	if err != nil || got.ID != it.ID || got.Title != "write docs" || got.BoardID != "p1" {
		t.Fatalf("get = %+v %v", got, err)
	}
	if _, err := st.GetBoardItem(ctx, b, it.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-user get err = %v, want ErrNotFound", err)
	}
	if _, err := st.UpdateBoardItem(ctx, b, it.ID, contracts.BoardItemPatch{}); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-user update err = %v, want ErrNotFound", err)
	}
	if err := st.DeleteBoardItem(ctx, b, it.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("cross-user delete err = %v, want ErrNotFound", err)
	}
	if l, err := st.ListBoardItems(ctx, b, contracts.BoardQuery{}); err != nil || len(l) != 0 {
		t.Errorf("other user list = %+v %v", l, err)
	}
	if _, err := st.GetBoardItem(ctx, a, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("missing get err = %v", err)
	}
	if _, err := st.CreateBoardItem(ctx, contracts.BoardItem{UserID: a, BoardID: "p1", Title: "   "}); err == nil {
		t.Error("empty title accepted")
	}
	if _, err := st.CreateBoardItem(ctx, contracts.BoardItem{UserID: a, BoardID: "p1", Title: "x", Status: "weird"}); !errors.Is(err, contracts.ErrInvalidTransition) {
		t.Errorf("bad create status err = %v", err)
	}
	long := mustItem(t, st, contracts.BoardItem{UserID: a, BoardID: "p1", Title: strings.Repeat("é", 300)})
	if r := []rune(long.Title); len(r) != contracts.MaxBoardTitleRunes {
		t.Errorf("title runes = %d, want %d", len(r), contracts.MaxBoardTitleRunes)
	}
	if g, _ := st.GetBoardItem(ctx, a, long.ID); len([]rune(g.Title)) != contracts.MaxBoardTitleRunes {
		t.Errorf("stored title runes = %d", len([]rune(g.Title)))
	}
}

func boardOrder(t *testing.T, st BoardTestStore, u string) {
	ctx := context.Background()
	mk := func(board, title, status, bot string) contracts.BoardItem {
		return mustItem(t, st, contracts.BoardItem{UserID: u, BoardID: board, Title: title, Status: status, AssigneeBotID: bot})
	}
	mk("p1", "d1", "done", "")
	mk("p1", "t1", "todo", "botA")
	mk("p1", "b1", "blocked", "botB")
	mk("p1", "i1", "in_progress", "botA")
	mk("p1", "t2", "todo", "")
	mk("p2", "other", "todo", "botA")
	l, err := st.ListBoardItems(ctx, u, contracts.BoardQuery{BoardID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(l); got != "t1,t2,i1,b1,d1" {
		t.Errorf("order = %s", got)
	}
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{}); len(l) != 6 {
		t.Errorf("all = %d", len(l))
	}
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{Status: "todo"}); len(l) != 3 {
		t.Errorf("status filter = %s", titles(l))
	}
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{AssigneeBotID: "botA"}); len(l) != 3 {
		t.Errorf("assignee filter = %s", titles(l))
	}
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{BoardID: "p1", AssigneeBotID: "botA", Status: "todo"}); titles(l) != "t1" {
		t.Errorf("combined filter = %s", titles(l))
	}
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{BoardID: "p1", Limit: 2}); titles(l) != "t1,t2" {
		t.Errorf("limit = %s", titles(l))
	}
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{UpdatedSince: time.Now().Add(-time.Hour)}); len(l) != 6 {
		t.Errorf("updated since past = %d", len(l))
	}
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{UpdatedSince: time.Now().Add(time.Hour)}); len(l) != 0 {
		t.Errorf("updated since future = %d", len(l))
	}
	// explicit sort wins inside a column
	mustItem(t, st, contracts.BoardItem{UserID: u, BoardID: "p3", Title: "late", Sort: 50})
	mustItem(t, st, contracts.BoardItem{UserID: u, BoardID: "p3", Title: "early", Sort: 5})
	if l, _ = st.ListBoardItems(ctx, u, contracts.BoardQuery{BoardID: "p3"}); titles(l) != "early,late" {
		t.Errorf("explicit sort = %s", titles(l))
	}
}

func boardPatch(t *testing.T, st BoardTestStore, u string) {
	ctx := context.Background()
	s := func(v string) *string { return &v }
	a := mustItem(t, st, contracts.BoardItem{UserID: u, BoardID: "p1", Title: "a"})
	b := mustItem(t, st, contracts.BoardItem{UserID: u, BoardID: "p1", Title: "b"})
	if _, err := st.UpdateBoardItem(ctx, u, a.ID, contracts.BoardItemPatch{Status: s("bogus")}); !errors.Is(err, contracts.ErrInvalidTransition) {
		t.Errorf("invalid status err = %v", err)
	}
	if _, err := st.UpdateBoardItem(ctx, u, a.ID, contracts.BoardItemPatch{Title: s("  ")}); err == nil {
		t.Error("empty title patch accepted")
	}
	// move to blocked with a reason, then out clears it
	got, err := st.UpdateBoardItem(ctx, u, a.ID, contracts.BoardItemPatch{Status: s("blocked"), BlockedReason: s("need the API key"), AssigneeBotID: s("botX")})
	if err != nil || got.Status != "blocked" || got.BlockedReason != "need the API key" || got.AssigneeBotID != "botX" {
		t.Fatalf("block = %+v %v", got, err)
	}
	got, err = st.UpdateBoardItem(ctx, u, a.ID, contracts.BoardItemPatch{Title: s("a2")})
	if err != nil || got.Title != "a2" || got.BlockedReason != "need the API key" || got.Status != "blocked" {
		t.Fatalf("title only patch = %+v %v", got, err)
	}
	got, err = st.UpdateBoardItem(ctx, u, a.ID, contracts.BoardItemPatch{Status: s("in_progress")})
	if err != nil || got.Status != "in_progress" || got.BlockedReason != "" {
		t.Fatalf("unblock = %+v %v", got, err)
	}
	if got, _ = st.GetBoardItem(ctx, u, a.ID); got.BlockedReason != "" || got.AssigneeBotID != "botX" {
		t.Errorf("stored after unblock = %+v", got)
	}
	// reason set in the same patch as a non-blocked status is kept
	got, err = st.UpdateBoardItem(ctx, u, a.ID, contracts.BoardItemPatch{Status: s("done"), BlockedReason: s("kept")})
	if err != nil || got.BlockedReason != "kept" {
		t.Errorf("reason in same patch = %+v %v", got, err)
	}
	// moving without sort puts the item last in the new column
	c := mustItem(t, st, contracts.BoardItem{UserID: u, BoardID: "p1", Title: "c", Status: "done"})
	got, err = st.UpdateBoardItem(ctx, u, b.ID, contracts.BoardItemPatch{Status: s("done")})
	if err != nil || got.Sort <= c.Sort {
		t.Errorf("moved sort = %d, c sort = %d (%v)", got.Sort, c.Sort, err)
	}
	// explicit sort in the same patch wins
	got, err = st.UpdateBoardItem(ctx, u, b.ID, contracts.BoardItemPatch{Sort: func() *int { v := -3; return &v }(), Ref: s("url")})
	if err != nil || got.Sort != -3 || got.Ref != "url" {
		t.Errorf("explicit sort = %+v %v", got, err)
	}
	l, _ := st.ListBoardItems(ctx, u, contracts.BoardQuery{Status: "done"})
	if len(l) == 0 || l[0].ID != b.ID {
		t.Errorf("done order = %s", titles(l))
	}
}

func boardDelete(t *testing.T, st BoardTestStore, a, b string) {
	ctx := context.Background()
	x := mustItem(t, st, contracts.BoardItem{UserID: a, BoardID: "p1", Title: "x"})
	mustItem(t, st, contracts.BoardItem{UserID: a, BoardID: "p1", Title: "y"})
	keep := mustItem(t, st, contracts.BoardItem{UserID: a, BoardID: "p2", Title: "keep"})
	other := mustItem(t, st, contracts.BoardItem{UserID: b, BoardID: "p1", Title: "theirs"})
	if err := st.DeleteBoardItem(ctx, a, x.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := st.DeleteBoardItem(ctx, a, x.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Errorf("second delete err = %v", err)
	}
	if err := st.DeleteBoard(ctx, a, "p1"); err != nil {
		t.Fatalf("DeleteBoard: %v", err)
	}
	if l, _ := st.ListBoardItems(ctx, a, contracts.BoardQuery{}); len(l) != 1 || l[0].ID != keep.ID {
		t.Errorf("after DeleteBoard = %s", titles(l))
	}
	if _, err := st.GetBoardItem(ctx, b, other.ID); err != nil {
		t.Errorf("other user's item lost: %v", err)
	}
	if err := st.DeleteBoard(ctx, a, "missing"); err != nil {
		t.Errorf("DeleteBoard of empty board err = %v", err)
	}
}

func briefSettings(t *testing.T, st BoardTestStore, a, b string) {
	ctx := context.Background()
	def := contracts.DefaultBriefSettings()
	got, err := st.GetBriefSettings(ctx, a)
	if err != nil || got.Enabled != def.Enabled || got.Time != "08:00" || got.TZ != "" || !got.LastSentAt.IsZero() {
		t.Fatalf("defaults = %+v %v", got, err)
	}
	// existing user settings must survive and not clobber brief columns
	if err := st.SaveUserSettings(ctx, a, contracts.UserSettings{AutoUpdateServers: false}); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.GetBriefSettings(ctx, a); !got.Enabled || got.Time != "08:00" {
		t.Errorf("brief after SaveUserSettings = %+v", got)
	}
	if err := st.SaveBriefSettings(ctx, a, contracts.BriefSettings{Enabled: false, Time: "06:30", TZ: "Europe/Berlin"}); err != nil {
		t.Fatal(err)
	}
	if us, _ := st.GetUserSettings(ctx, a); us.AutoUpdateServers {
		t.Error("SaveBriefSettings clobbered auto_update_servers")
	}
	got, _ = st.GetBriefSettings(ctx, a)
	if got.Enabled || got.Time != "06:30" || got.TZ != "Europe/Berlin" {
		t.Errorf("saved = %+v", got)
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := st.MarkBriefSent(ctx, a, at); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetBriefSettings(ctx, a)
	if !got.LastSentAt.Equal(at) || got.Time != "06:30" {
		t.Errorf("after mark = %+v", got)
	}
	// saving keeps LastSentAt; saving user settings keeps brief
	if err := st.SaveBriefSettings(ctx, a, contracts.BriefSettings{Enabled: true, Time: "07:00"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveUserSettings(ctx, a, contracts.UserSettings{AutoUpdateServers: true}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetBriefSettings(ctx, a)
	if !got.LastSentAt.Equal(at) || !got.Enabled || got.Time != "07:00" || got.TZ != "" {
		t.Errorf("after resave = %+v", got)
	}
	// MarkBriefSent on a user with no settings row keeps defaults and auto-update on
	if err := st.MarkBriefSent(ctx, b, at); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetBriefSettings(ctx, b)
	if !got.Enabled || got.Time != "08:00" || !got.LastSentAt.Equal(at) {
		t.Errorf("mark on fresh user = %+v", got)
	}
	if us, _ := st.GetUserSettings(ctx, b); !us.AutoUpdateServers {
		t.Error("fresh MarkBriefSent turned off auto update")
	}
}

func briefUsers(t *testing.T, st BoardTestStore, withBot, noBot, disabled string) {
	ctx := context.Background()
	if _, err := st.DefaultBot(ctx, withBot); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DefaultBot(ctx, disabled); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveBriefSettings(ctx, disabled, contracts.BriefSettings{Enabled: false, Time: "08:00"}); err != nil {
		t.Fatal(err)
	}
	ids, err := st.BriefUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	has := func(id string) bool {
		for _, x := range ids {
			if x == id {
				return true
			}
		}
		return false
	}
	if !has(withBot) {
		t.Error("user with a bot missing from BriefUsers")
	}
	if has(disabled) {
		t.Error("user with brief disabled listed")
	}
	if has(noBot) {
		t.Error("user without bots listed")
	}
}

func inboxDismissed(t *testing.T, st BoardTestStore, a, b string) {
	ctx := context.Background()
	got, err := st.ListInboxDismissed(ctx, a)
	if err != nil || len(got) != 0 {
		t.Fatalf("fresh = %v err %v", got, err)
	}
	if err := st.DismissInbox(ctx, a, []string{"failed:t1", "result:t2", ""}); err != nil {
		t.Fatalf("DismissInbox: %v", err)
	}
	// idempotent
	if err := st.DismissInbox(ctx, a, []string{"failed:t1"}); err != nil {
		t.Fatalf("DismissInbox again: %v", err)
	}
	if err := st.DismissInbox(ctx, a, nil); err != nil {
		t.Fatalf("DismissInbox empty: %v", err)
	}
	got, err = st.ListInboxDismissed(ctx, a)
	if err != nil || len(got) != 2 || !got["failed:t1"] || !got["result:t2"] || got["failed:t3"] {
		t.Fatalf("a = %v err %v", got, err)
	}
	// per user
	if got, _ = st.ListInboxDismissed(ctx, b); len(got) != 0 {
		t.Fatalf("b sees a's dismissals: %v", got)
	}
}
