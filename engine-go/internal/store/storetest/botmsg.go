package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// BotMsgStore is what the Phase 3 suite needs: the full store plus bots and
// bot messaging.
type BotMsgStore interface {
	contracts.Store
	contracts.BotStore
	contracts.BotMsgStore
}

// RunBotMsg runs the Phase 3 suite (channel rosters, bot links, message meta)
// against st. Each subtest creates its own users.
func RunBotMsg(t *testing.T, st BotMsgStore) {
	var seq int
	var mu sync.Mutex
	user := func(t *testing.T) string {
		t.Helper()
		mu.Lock()
		seq++
		n := seq
		mu.Unlock()
		u, err := st.CreateUser(context.Background(), fmt.Sprintf("bm%d-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	t.Run("ChannelRoster", func(t *testing.T) { bmRoster(t, st, user(t), user(t)) })
	t.Run("ChannelLead", func(t *testing.T) { bmLead(t, st, user(t)) })
	t.Run("ChannelFull", func(t *testing.T) { bmFull(t, st, user(t)) })
	t.Run("ChannelDelete", func(t *testing.T) { bmChannelDelete(t, st, user(t)) })
	t.Run("LinksCRUD", func(t *testing.T) { bmLinks(t, st, user(t), user(t)) })
	t.Run("LinkRequestKey", func(t *testing.T) { bmRequestKey(t, st, user(t), user(t)) })
	t.Run("LinkCounts", func(t *testing.T) { bmCounts(t, st, user(t), user(t)) })
	t.Run("LinksForTaskAndExchange", func(t *testing.T) { bmExchange(t, st, user(t), user(t)) })
	t.Run("MessageMeta", func(t *testing.T) { bmMeta(t, st, user(t)) })
	t.Run("ThreadTitle", func(t *testing.T) { bmTitle(t, st, user(t), user(t)) })
}

func bmChannel(t *testing.T, st BotMsgStore, u, title string) contracts.Thread {
	t.Helper()
	th, err := st.CreateThread(context.Background(), u, contracts.Thread{Title: title, Kind: contracts.ThreadKindChannel})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	return th
}

func bmAdd(t *testing.T, st BotMsgStore, u, thread, bot string) contracts.ChannelMember {
	t.Helper()
	m, err := st.AddChannelMember(context.Background(), contracts.ChannelMember{ThreadID: thread, UserID: u, BotID: bot})
	if err != nil {
		t.Fatalf("AddChannelMember(%s): %v", bot, err)
	}
	return m
}

func bmIDs(ms []contracts.ChannelMember) string {
	var ids []string
	for _, m := range ms {
		tag := m.BotID
		if m.IsLead {
			tag += "*"
		}
		ids = append(ids, tag)
	}
	return strings.Join(ids, ",")
}

func bmRoster(t *testing.T, st BotMsgStore, a, b string) {
	ctx := context.Background()
	th := bmChannel(t, st, a, "crew")
	if ms, err := st.ListChannelMembers(ctx, a, th.ID); err != nil || len(ms) != 0 {
		t.Fatalf("empty roster = %v %v", ms, err)
	}
	first := bmAdd(t, st, a, th.ID, "bot-a")
	if !first.IsLead || first.JoinedAt.IsZero() {
		t.Fatalf("first member = %+v, want lead with joined_at", first)
	}
	bmAdd(t, st, a, th.ID, "bot-b")
	bmAdd(t, st, a, th.ID, "bot-c")
	// Adding twice keeps one row and the original lead flag.
	again := bmAdd(t, st, a, th.ID, "bot-b")
	if again.IsLead {
		t.Fatalf("re-adding bot-b made it lead")
	}
	ms, err := st.ListChannelMembers(ctx, a, th.ID)
	if err != nil || bmIDs(ms) != "bot-a*,bot-b,bot-c" {
		t.Fatalf("roster = %q %v", bmIDs(ms), err)
	}
	// A second channel for the same bot; ListChannelsForBot sees both, not other users'.
	th2 := bmChannel(t, st, a, "other")
	bmAdd(t, st, a, th2.ID, "bot-b")
	chans, err := st.ListChannelsForBot(ctx, a, "bot-b")
	if err != nil || len(chans) != 2 {
		t.Fatalf("channels of bot-b = %v %v", chans, err)
	}
	if chans, _ := st.ListChannelsForBot(ctx, b, "bot-b"); len(chans) != 0 {
		t.Fatalf("another user sees channels: %v", chans)
	}
	if ms, _ := st.ListChannelMembers(ctx, b, th.ID); len(ms) != 0 {
		t.Fatalf("another user sees the roster: %v", ms)
	}
	// Remove a non-lead; removing it again is ErrNotFound.
	if err := st.RemoveChannelMember(ctx, a, th.ID, "bot-c"); err != nil {
		t.Fatalf("RemoveChannelMember: %v", err)
	}
	if err := st.RemoveChannelMember(ctx, a, th.ID, "bot-c"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("second remove = %v, want ErrNotFound", err)
	}
	if err := st.RemoveChannelMember(ctx, b, th.ID, "bot-a"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("remove by another user = %v, want ErrNotFound", err)
	}
}

func bmLead(t *testing.T, st BotMsgStore, u string) {
	ctx := context.Background()
	th := bmChannel(t, st, u, "lead")
	for _, b := range []string{"a", "b", "c"} {
		bmAdd(t, st, u, th.ID, b)
	}
	if err := st.SetChannelLead(ctx, u, th.ID, "c"); err != nil {
		t.Fatalf("SetChannelLead: %v", err)
	}
	ms, _ := st.ListChannelMembers(ctx, u, th.ID)
	if bmIDs(ms) != "c*,a,b" {
		t.Fatalf("after lead change = %q, want c*,a,b", bmIDs(ms))
	}
	if err := st.SetChannelLead(ctx, u, th.ID, "ghost"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("lead of a non-member = %v, want ErrNotFound", err)
	}
	// Removing the lead hands over to the next member, keeping exactly one lead.
	if err := st.RemoveChannelMember(ctx, u, th.ID, "c"); err != nil {
		t.Fatal(err)
	}
	ms, _ = st.ListChannelMembers(ctx, u, th.ID)
	leads := 0
	for _, m := range ms {
		if m.IsLead {
			leads++
		}
	}
	if len(ms) != 2 || leads != 1 || !ms[0].IsLead {
		t.Fatalf("after removing the lead = %q", bmIDs(ms))
	}
	// Removing everyone is fine; a fresh member is lead again.
	for _, m := range ms {
		if err := st.RemoveChannelMember(ctx, u, th.ID, m.BotID); err != nil {
			t.Fatal(err)
		}
	}
	if m := bmAdd(t, st, u, th.ID, "z"); !m.IsLead {
		t.Fatalf("first member of an emptied channel is not lead")
	}
}

func bmFull(t *testing.T, st BotMsgStore, u string) {
	ctx := context.Background()
	th := bmChannel(t, st, u, "full")
	for i := 0; i < contracts.MaxChannelMembers; i++ {
		bmAdd(t, st, u, th.ID, fmt.Sprintf("bot-%d", i))
	}
	_, err := st.AddChannelMember(ctx, contracts.ChannelMember{ThreadID: th.ID, UserID: u, BotID: "bot-extra"})
	if !errors.Is(err, contracts.ErrChannelFull) {
		t.Fatalf("7th member = %v, want ErrChannelFull", err)
	}
	// An existing member is still fine at the cap, and leaving frees a slot.
	bmAdd(t, st, u, th.ID, "bot-0")
	if err := st.RemoveChannelMember(ctx, u, th.ID, "bot-3"); err != nil {
		t.Fatal(err)
	}
	bmAdd(t, st, u, th.ID, "bot-extra")
	if ms, _ := st.ListChannelMembers(ctx, u, th.ID); len(ms) != contracts.MaxChannelMembers {
		t.Fatalf("roster size = %d", len(ms))
	}
}

func bmChannelDelete(t *testing.T, st BotMsgStore, u string) {
	ctx := context.Background()
	th := bmChannel(t, st, u, "gone")
	bmAdd(t, st, u, th.ID, "a")
	if err := st.DeleteThread(ctx, u, th.ID); err != nil {
		t.Fatal(err)
	}
	if ms, _ := st.ListChannelMembers(ctx, u, th.ID); len(ms) != 0 {
		t.Fatalf("roster of a deleted channel survives: %v", ms)
	}
}

func bmLink(u, from, to string) contracts.BotLink {
	return contracts.BotLink{UserID: u, FromBotID: from, ToBotID: to, Kind: contracts.BotLinkMessage, ExpectReply: true,
		FromTaskID: "ft", FromThreadID: "fth", ToThreadID: "tth", Text: "hello", Hop: 1}
}

func bmLinks(t *testing.T, st BotMsgStore, u, other string) {
	ctx := context.Background()
	l, dup, err := st.CreateBotLink(ctx, bmLink(u, "a", "b"))
	if err != nil || dup {
		t.Fatalf("CreateBotLink = %v dup=%v", err, dup)
	}
	if l.ID == "" || l.Status != contracts.BotLinkSent || l.CreatedAt.IsZero() || l.Kind != contracts.BotLinkMessage {
		t.Fatalf("defaults not filled: %+v", l)
	}
	got, err := st.GetBotLink(ctx, u, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FromBotID != "a" || got.ToBotID != "b" || !got.ExpectReply || got.Hop != 1 || got.Text != "hello" ||
		got.FromTaskID != "ft" || got.FromThreadID != "fth" || got.ToThreadID != "tth" || got.Status != contracts.BotLinkSent {
		t.Fatalf("round trip = %+v", got)
	}
	if _, err := st.GetBotLink(ctx, other, l.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("another user's GetBotLink = %v, want ErrNotFound", err)
	}
	if _, err := st.GetBotLink(ctx, u, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("missing GetBotLink = %v, want ErrNotFound", err)
	}
	// ExpectReply=false round-trips as false.
	nl := bmLink(u, "b", "a")
	nl.ExpectReply = false
	nl.Kind = contracts.BotLinkReply
	nl.ParentLinkID = l.ID
	c, _, err := st.CreateBotLink(ctx, nl)
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := st.GetBotLink(ctx, u, c.ID); g.ExpectReply || g.Kind != contracts.BotLinkReply || g.ParentLinkID != l.ID {
		t.Fatalf("reply link = %+v", g)
	}
	// Update.
	status, task, reason, tth := contracts.BotLinkDelivered, "to-task", "because", "new-thread"
	up, err := st.UpdateBotLink(ctx, u, l.ID, contracts.BotLinkPatch{Status: &status, ToTaskID: &task, Reason: &reason, ToThreadID: &tth})
	if err != nil || up.Status != contracts.BotLinkDelivered || up.ToTaskID != "to-task" || up.Reason != "because" || up.ToThreadID != "new-thread" {
		t.Fatalf("UpdateBotLink = %+v %v", up, err)
	}
	only := contracts.BotLinkAnswered
	if up, _ = st.UpdateBotLink(ctx, u, l.ID, contracts.BotLinkPatch{Status: &only}); up.Status != contracts.BotLinkAnswered || up.ToTaskID != "to-task" {
		t.Fatalf("partial update lost fields: %+v", up)
	}
	if _, err := st.UpdateBotLink(ctx, other, l.ID, contracts.BotLinkPatch{Status: &only}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("another user's UpdateBotLink = %v, want ErrNotFound", err)
	}
	// Text is clipped to 8000 runes.
	big := bmLink(u, "a", "b")
	big.Text = strings.Repeat("é", contracts.MaxBotLinkText+50)
	b, _, err := st.CreateBotLink(ctx, big)
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := st.GetBotLink(ctx, u, b.ID); len([]rune(g.Text)) != contracts.MaxBotLinkText {
		t.Fatalf("text not clipped: %d runes", len([]rune(g.Text)))
	}
}

func bmRequestKey(t *testing.T, st BotMsgStore, u, other string) {
	ctx := context.Background()
	l := bmLink(u, "a", "b")
	l.RequestKey = "task1\x1freq1"
	first, dup, err := st.CreateBotLink(ctx, l)
	if err != nil || dup {
		t.Fatalf("first = %v dup=%v", err, dup)
	}
	l2 := bmLink(u, "a", "c")
	l2.RequestKey = l.RequestKey
	second, dup, err := st.CreateBotLink(ctx, l2)
	if err != nil || !dup || second.ID != first.ID || second.ToBotID != "b" {
		t.Fatalf("second = %+v dup=%v err=%v, want the first row", second, dup, err)
	}
	if f, err := st.FindBotLinkByKey(ctx, u, l.RequestKey); err != nil || f.ID != first.ID {
		t.Fatalf("FindBotLinkByKey = %+v %v", f, err)
	}
	if _, err := st.FindBotLinkByKey(ctx, u, "unknown"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("unknown key = %v, want ErrNotFound", err)
	}
	// Keys are per user.
	lo := bmLink(other, "a", "b")
	lo.RequestKey = l.RequestKey
	if o, dup, err := st.CreateBotLink(ctx, lo); err != nil || dup || o.ID == first.ID {
		t.Fatalf("another user's same key = %+v dup=%v err=%v", o, dup, err)
	}
	// Empty keys never collide.
	for i := 0; i < 2; i++ {
		if _, dup, err := st.CreateBotLink(ctx, bmLink(u, "a", "b")); err != nil || dup {
			t.Fatalf("empty key #%d = dup %v err %v", i, dup, err)
		}
	}
	// Concurrent creates with one key yield exactly one original.
	var wg sync.WaitGroup
	var mu sync.Mutex
	originals := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x := bmLink(u, "x", "y")
			x.RequestKey = "race"
			if _, dup, err := st.CreateBotLink(ctx, x); err == nil && !dup {
				mu.Lock()
				originals++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if originals != 1 {
		t.Fatalf("%d concurrent creates were original, want 1", originals)
	}
}

func bmCounts(t *testing.T, st BotMsgStore, u, other string) {
	ctx := context.Background()
	now := time.Now().UTC()
	mk := func(user, from, to string, age time.Duration, status string) {
		l := bmLink(user, from, to)
		l.CreatedAt = now.Add(-age)
		l.Status = status
		if _, _, err := st.CreateBotLink(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	mk(u, "a", "b", time.Minute, contracts.BotLinkSent)
	mk(u, "b", "a", 2*time.Minute, contracts.BotLinkAnswered) // reverse direction counts
	mk(u, "a", "b", 5*time.Minute, contracts.BotLinkBlocked)  // blocked never counts
	mk(u, "a", "b", 30*time.Minute, contracts.BotLinkSent)    // outside 10 min
	mk(u, "a", "c", time.Minute, contracts.BotLinkDelivered)  // another pair
	mk(u, "a", "d", 3*time.Hour, contracts.BotLinkSent)       // outside the hour
	mk(other, "a", "b", time.Minute, contracts.BotLinkSent)   // another user
	ten := now.Add(-10 * time.Minute)
	if n, err := st.CountBotLinksPair(ctx, u, "a", "b", ten); err != nil || n != 2 {
		t.Fatalf("pair a-b in 10 min = %d %v, want 2", n, err)
	}
	if n, _ := st.CountBotLinksPair(ctx, u, "b", "a", ten); n != 2 {
		t.Fatalf("pair b-a in 10 min = %d, want 2 (either direction)", n)
	}
	if n, _ := st.CountBotLinksPair(ctx, u, "a", "b", now.Add(-time.Hour)); n != 3 {
		t.Fatalf("pair a-b in an hour = %d, want 3", n)
	}
	if n, _ := st.CountBotLinksPair(ctx, u, "a", "c", ten); n != 1 {
		t.Fatalf("pair a-c = %d, want 1", n)
	}
	if n, err := st.CountBotLinksUser(ctx, u, now.Add(-time.Hour)); err != nil || n != 4 {
		t.Fatalf("user links in an hour = %d %v, want 4", n, err)
	}
	if n, _ := st.CountBotLinksUser(ctx, u, now.Add(-24*time.Hour)); n != 5 {
		t.Fatalf("user links in a day = %d, want 5", n)
	}
	if n, _ := st.CountBotLinksUser(ctx, other, now.Add(-time.Hour)); n != 1 {
		t.Fatalf("other user links = %d, want 1", n)
	}
}

func bmExchange(t *testing.T, st BotMsgStore, u, other string) {
	ctx := context.Background()
	now := time.Now().UTC()
	mk := func(parent, kind, from, to, fromTask, toTask string, age time.Duration) contracts.BotLink {
		l := bmLink(u, from, to)
		l.ParentLinkID, l.Kind, l.FromTaskID, l.ToTaskID = parent, kind, fromTask, toTask
		l.CreatedAt = now.Add(-age)
		l.Text = kind + ":" + from + ">" + to
		out, _, err := st.CreateBotLink(ctx, l)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	root := mk("", contracts.BotLinkMessage, "a", "b", "tA", "tB", 3*time.Minute)
	rep := mk(root.ID, contracts.BotLinkReply, "b", "a", "tB", "tA2", 2*time.Minute)
	follow := mk(rep.ID, contracts.BotLinkMessage, "a", "b", "tA2", "tB2", time.Minute)
	mk("", contracts.BotLinkMessage, "a", "c", "tA", "tC", time.Minute) // unrelated root

	ex, err := st.ListExchange(ctx, u, root.ID)
	if err != nil || len(ex) != 3 || ex[0].ID != root.ID || ex[1].ID != rep.ID || ex[2].ID != follow.ID {
		t.Fatalf("exchange = %v %v", ex, err)
	}
	if ex, _ := st.ListExchange(ctx, u, follow.ID); len(ex) != 1 {
		t.Fatalf("exchange of a leaf = %d links", len(ex))
	}
	if _, err := st.ListExchange(ctx, other, root.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("another user's exchange = %v, want ErrNotFound", err)
	}
	if _, err := st.ListExchange(ctx, u, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("unknown exchange = %v, want ErrNotFound", err)
	}
	// Everything between a and b, either direction, oldest first; the other pair and user stay out.
	bt, err := st.ListBotLinksBetween(ctx, u, "b", "a", 0)
	if err != nil || len(bt) != 3 || bt[0].ID != root.ID || bt[1].ID != rep.ID || bt[2].ID != follow.ID {
		t.Fatalf("links between b and a = %v %v", bt, err)
	}
	if bt, _ := st.ListBotLinksBetween(ctx, u, "a", "b", 2); len(bt) != 2 || bt[0].ID != rep.ID || bt[1].ID != follow.ID {
		t.Fatalf("limited links = %v, want the newest two oldest-first", bt)
	}
	if bt, _ := st.ListBotLinksBetween(ctx, other, "a", "b", 0); len(bt) != 0 {
		t.Fatalf("another user sees links between the bots: %v", bt)
	}
	// Links of a task: the ones it sent and the ones that created it.
	ls, err := st.ListBotLinksForTask(ctx, u, "tA2")
	if err != nil || len(ls) != 2 || ls[0].ID != rep.ID || ls[1].ID != follow.ID {
		t.Fatalf("links for tA2 = %v %v", ls, err)
	}
	if ls, _ := st.ListBotLinksForTask(ctx, u, "tB"); len(ls) != 2 {
		t.Fatalf("links for tB = %d, want 2", len(ls))
	}
	if ls, _ := st.ListBotLinksForTask(ctx, other, "tB"); len(ls) != 0 {
		t.Fatalf("another user sees links: %v", ls)
	}
	if ls, err := st.ListBotLinksForTask(ctx, u, ""); err != nil || len(ls) != 0 {
		t.Fatalf("empty task id = %v %v", ls, err)
	}
}

func bmMeta(t *testing.T, st BotMsgStore, u string) {
	ctx := context.Background()
	th, err := st.CreateThread(ctx, u, contracts.Thread{Title: "meta"})
	if err != nil {
		t.Fatal(err)
	}
	line := contracts.SystemLine{Line: contracts.LineGuard, Bots: []string{"a", "b"}, Code: contracts.GuardPairRate, Text: "Stopped"}
	for _, m := range []contracts.Message{
		{ID: "plain", ThreadID: th.ID, Role: "user", Content: "hi"},
		{ID: "line", ThreadID: th.ID, Role: "system", Content: "Stopped: too many", AuthorKind: contracts.AuthorSystem, Meta: line.Meta()},
		{ID: "bot", ThreadID: th.ID, Role: "user", Content: "ping", AuthorKind: contracts.AuthorBot, AuthorBotID: "a",
			Meta: contracts.SystemLine{Line: contracts.LineMessageFrom, Bots: []string{"a"}, LinkID: "l1", Text: "ping"}.Meta()},
	} {
		if err := st.SaveMessage(ctx, u, m); err != nil {
			t.Fatalf("SaveMessage(%s): %v", m.ID, err)
		}
	}
	ms, err := st.ListMessages(ctx, u, th.ID)
	if err != nil || len(ms) != 3 {
		t.Fatalf("ListMessages = %d %v", len(ms), err)
	}
	by := map[string]contracts.Message{}
	for _, m := range ms {
		by[m.ID] = m
	}
	if by["plain"].Meta != "" {
		t.Fatalf("plain message has meta %q", by["plain"].Meta)
	}
	got, ok := contracts.ParseSystemLine(by["line"].Meta)
	if !ok || got.Line != contracts.LineGuard || got.Code != contracts.GuardPairRate || len(got.Bots) != 2 {
		t.Fatalf("guard line = %+v ok=%v (meta %q)", got, ok, by["line"].Meta)
	}
	if by["line"].AuthorKind != contracts.AuthorSystem {
		t.Fatalf("line author kind = %q", by["line"].AuthorKind)
	}
	bl, ok := contracts.ParseSystemLine(by["bot"].Meta)
	if !ok || bl.Line != contracts.LineMessageFrom || bl.LinkID != "l1" || by["bot"].AuthorBotID != "a" {
		t.Fatalf("bot message = %+v ok=%v author=%q", bl, ok, by["bot"].AuthorBotID)
	}
}

func bmTitle(t *testing.T, st BotMsgStore, u, other string) {
	ctx := context.Background()
	th := bmChannel(t, st, u, "old")
	if err := st.SetThreadTitle(ctx, u, th.ID, "new name"); err != nil {
		t.Fatalf("SetThreadTitle: %v", err)
	}
	if g, _ := st.GetThread(ctx, u, th.ID); g.Title != "new name" || g.Kind != contracts.ThreadKindChannel {
		t.Fatalf("thread = %+v", g)
	}
	if err := st.SetThreadBot(ctx, u, th.ID, "lead-bot"); err != nil {
		t.Fatalf("SetThreadBot: %v", err)
	}
	if g, _ := st.GetThread(ctx, u, th.ID); g.BotID != "lead-bot" {
		t.Fatalf("thread bot = %q", g.BotID)
	}
	if err := st.SetThreadBot(ctx, other, th.ID, "x"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("another user's SetThreadBot = %v, want ErrNotFound", err)
	}
	if err := st.SetThreadTitle(ctx, u, "missing", "x"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("missing thread = %v, want ErrNotFound", err)
	}
	if err := st.SetThreadTitle(ctx, other, th.ID, "hijack"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("another user's thread = %v, want ErrNotFound", err)
	}
}
