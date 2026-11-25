package storetest

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// angleVec is a unit vector in the plane of axes (axis, axis+1) whose cosine
// with angleVec(axis, 1) is c. Two such vectors on the same axis with
// different c are near-duplicates below the add-time dedup (0.95) when
// 0.92 <= cos < 0.95.
func angleVec(axis int, c float64) []float32 {
	v := make([]float32, 384)
	v[axis%384] = float32(c)
	v[(axis+1)%384] = float32(math.Sqrt(1 - c*c))
	return v
}

// runBotMemory covers the Phase 4 additions to the memory store: bot-private
// scope, scoped dedup and recall, and the consolidator.
func runBotMemory(t *testing.T, st MemoryStore, user func(*testing.T) string,
	mustAdd func(*testing.T, contracts.Memory) string, ids func([]contracts.Memory) []string) {
	ctx := context.Background()
	has := func(ms []contracts.Memory, id string) bool {
		for _, m := range ms {
			if m.ID == id {
				return true
			}
		}
		return false
	}
	cons := func(t *testing.T) contracts.MemoryConsolidator {
		t.Helper()
		c, ok := st.(contracts.MemoryConsolidator)
		if !ok {
			t.Fatal("store does not implement contracts.MemoryConsolidator")
		}
		return c
	}
	get := func(t *testing.T, u, id string) contracts.Memory {
		t.Helper()
		m, err := st.GetMemory(ctx, u, id)
		if err != nil {
			t.Fatalf("GetMemory(%s): %v", id, err)
		}
		return m
	}

	t.Run("bot_scoped_dedup", func(t *testing.T) {
		u := user(t)
		const text = "Invoices go out on the first of the month"
		shared := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: text})
		if m := get(t, u, shared); m.Scope != contracts.MemScopeShared || m.BotID != "" || m.LastUsedAt != 0 {
			t.Fatalf("shared defaults = %+v", m)
		}
		a := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: text, Scope: contracts.MemScopeBot, BotID: "botA"})
		b := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: text, Scope: contracts.MemScopeBot, BotID: "botB"})
		if a == shared || b == shared || a == b {
			t.Fatalf("same text must live once shared and once per bot: %s %s %s", shared, a, b)
		}
		if m := get(t, u, a); m.Scope != contracts.MemScopeBot || m.BotID != "botA" {
			t.Fatalf("bot memory = %+v", m)
		}
		// A repeat inside the same scope bumps.
		id, dup, err := st.AddMemory(ctx, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: " " + text + "! ", Importance: 5,
			Scope: contracts.MemScopeBot, BotID: "botA"})
		if err != nil || !dup || id != a {
			t.Fatalf("dup in bot = %q %v %v (want %q)", id, dup, err, a)
		}
		if m := get(t, u, a); m.Importance != 5 {
			t.Fatalf("bump = %+v", m)
		}
		id, dup, err = st.AddMemory(ctx, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: text, Scope: contracts.MemScopeShared, BotID: "botA"})
		if err != nil || !dup || id != shared {
			t.Fatalf("dup in shared (written by a bot) = %q %v %v (want %q)", id, dup, err, shared)
		}
		if m := get(t, u, shared); m.BotID != "" {
			t.Fatalf("shared memory changed owner: %+v", m)
		}
		// Invalid input.
		if _, _, err := st.AddMemory(ctx, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "orphan", Scope: contracts.MemScopeBot}); err == nil {
			t.Fatal("bot scope without a bot id accepted")
		}
		if _, _, err := st.AddMemory(ctx, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "weird", Scope: "team"}); err == nil {
			t.Fatal("unknown scope accepted")
		}
		// Cosine dedup is scoped too: the same vector may be shared and private.
		v := unitVec(9)
		s2 := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "one phrasing", Embedding: v, EmbedModel: "m"})
		p2 := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "another phrasing", Embedding: v, EmbedModel: "m",
			Scope: contracts.MemScopeBot, BotID: "botA"})
		if s2 == p2 {
			t.Fatal("cosine dedup crossed scopes")
		}
		if id, dup, _ := st.AddMemory(ctx, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "third phrasing", Embedding: v, EmbedModel: "m",
			Scope: contracts.MemScopeBot, BotID: "botA"}); !dup || id != p2 {
			t.Fatalf("cosine dedup inside a bot = %q %v", id, dup)
		}
		if id, dup, _ := st.AddMemory(ctx, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "fourth phrasing", Embedding: v, EmbedModel: "m"}); !dup || id != s2 {
			t.Fatalf("cosine dedup inside shared = %q %v", id, dup)
		}
	})

	t.Run("bot_scoped_recall", func(t *testing.T) {
		u := user(t)
		sh := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "shared secret handshake is wave", BotID: "botA"})
		pa := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "alpha secret handshake is nod", Scope: contracts.MemScopeBot, BotID: "botA"})
		pb := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "beta secret handshake is bow", Scope: contracts.MemScopeBot, BotID: "botB"})

		res, err := st.SearchMemories(ctx, u, "secret handshake", nil, contracts.MemorySearch{BotID: "botA"})
		if err != nil || !has(res, sh) || !has(res, pa) || has(res, pb) || len(res) != 2 {
			t.Fatalf("bot A recall = %v %v", ids(res), err)
		}
		res, _ = st.SearchMemories(ctx, u, "secret handshake", nil, contracts.MemorySearch{BotID: "botB"})
		if !has(res, sh) || !has(res, pb) || has(res, pa) || len(res) != 2 {
			t.Fatalf("bot B recall = %v", ids(res))
		}
		res, _ = st.SearchMemories(ctx, u, "secret handshake", nil, contracts.MemorySearch{BotID: "botA", OwnOnly: true})
		if len(res) != 1 || res[0].ID != pa {
			t.Fatalf("own only = %v", ids(res))
		}
		res, _ = st.SearchMemories(ctx, u, "secret handshake", nil, contracts.MemorySearch{BotID: "botC"})
		if len(res) != 1 || res[0].ID != sh {
			t.Fatalf("bot without memories = %v", ids(res))
		}
		res, _ = st.SearchMemories(ctx, u, "secret handshake", nil, contracts.MemorySearch{})
		if len(res) != 3 {
			t.Fatalf("no scope filter = %v", ids(res))
		}
		// The recent browse (empty query) and the vector half honour it too.
		res, _ = st.SearchMemories(ctx, u, "", nil, contracts.MemorySearch{BotID: "botA"})
		if has(res, pb) || !has(res, pa) || !has(res, sh) {
			t.Fatalf("browse = %v", ids(res))
		}
		vb := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "vector only note beta", Embedding: unitVec(20), EmbedModel: "m",
			Scope: contracts.MemScopeBot, BotID: "botB"})
		res, _ = st.SearchMemories(ctx, u, "", unitVec(20), contracts.MemorySearch{BotID: "botA", EmbedModel: "m"})
		if has(res, vb) {
			t.Fatalf("vector recall leaked another bot's memory: %v", ids(res))
		}
		res, _ = st.SearchMemories(ctx, u, "", unitVec(20), contracts.MemorySearch{BotID: "botB", EmbedModel: "m"})
		if !has(res, vb) {
			t.Fatalf("vector recall misses own memory: %v", ids(res))
		}

		// ListMemories filters (vb is a fourth memory: private to B).
		l, _ := st.ListMemories(ctx, u, contracts.MemoryList{Scope: contracts.MemScopeBot})
		if len(l) != 3 || has(l, sh) {
			t.Fatalf("list scope bot = %v", ids(l))
		}
		l, _ = st.ListMemories(ctx, u, contracts.MemoryList{Scope: contracts.MemScopeShared})
		if len(l) != 1 || l[0].ID != sh || l[0].Scope != contracts.MemScopeShared {
			t.Fatalf("list scope shared = %v", ids(l))
		}
		l, _ = st.ListMemories(ctx, u, contracts.MemoryList{BotID: "botA"})
		if len(l) != 2 || !has(l, sh) || !has(l, pa) { // bot_id is also the writer of a shared memory
			t.Fatalf("list bot A = %v", ids(l))
		}
		l, _ = st.ListMemories(ctx, u, contracts.MemoryList{BotID: "botA", Scope: contracts.MemScopeBot})
		if len(l) != 1 || l[0].ID != pa || l[0].BotID != "botA" {
			t.Fatalf("list bot A private = %v", ids(l))
		}
	})

	t.Run("bot_scope_delete_restores_per_scope", func(t *testing.T) {
		u := user(t)
		add := func(text, scope, bot string) string {
			return mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: text, Scope: scope, BotID: bot})
		}
		old := add("The deploy port is 8080", contracts.MemScopeBot, "botA")
		nw := add("The deploy port is 9090", contracts.MemScopeBot, "botA")
		if err := st.SupersedeMemory(ctx, u, old, nw); err != nil {
			t.Fatal(err)
		}
		// The same text is current in the SHARED scope: that must not block the restore.
		add("The deploy port is 8080", contracts.MemScopeShared, "")
		if err := st.DeleteMemory(ctx, u, nw); err != nil {
			t.Fatal(err)
		}
		if m := get(t, u, old); m.ValidTo != 0 || m.SupersededBy != "" {
			t.Fatalf("private memory not restored: %+v", m)
		}
		// But the same text current in the same bot does block it.
		old2 := add("Backups run at night", contracts.MemScopeBot, "botA")
		nw2 := add("Backups run at noon", contracts.MemScopeBot, "botA")
		if err := st.SupersedeMemory(ctx, u, old2, nw2); err != nil {
			t.Fatal(err)
		}
		add("Backups run at night", contracts.MemScopeBot, "botA")
		if err := st.DeleteMemory(ctx, u, nw2); err != nil {
			t.Fatal(err)
		}
		if m := get(t, u, old2); m.ValidTo == 0 {
			t.Fatalf("restored although the text is current again in the bot: %+v", m)
		}
	})

	t.Run("touch_and_users", func(t *testing.T) {
		c := cons(t)
		u, other := user(t), user(t)
		a := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "touch me"})
		b := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "touch me not"})
		o := mustAdd(t, contracts.Memory{UserID: other, Kind: contracts.MemFact, Text: "belongs to someone else"})
		users, err := c.MemoryUsers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, id := range users {
			seen[id] = true
		}
		if !seen[u] || !seen[other] {
			t.Fatalf("MemoryUsers = %v", users)
		}
		if err := c.TouchMemories(ctx, u, []string{a, o, "nope"}, 1234567); err != nil {
			t.Fatal(err)
		}
		if m := get(t, u, a); m.LastUsedAt != 1234567 {
			t.Fatalf("touched = %+v", m)
		}
		if m := get(t, u, b); m.LastUsedAt != 0 {
			t.Fatalf("untouched = %+v", m)
		}
		if m := get(t, other, o); m.LastUsedAt != 0 {
			t.Fatalf("another user's memory touched: %+v", m)
		}
		before := time.Now().UnixMilli()
		if err := c.TouchMemories(ctx, u, []string{b}, 0); err != nil {
			t.Fatal(err)
		}
		if m := get(t, u, b); m.LastUsedAt < before {
			t.Fatalf("touch at 0 = %+v", m)
		}
		if err := c.TouchMemories(ctx, u, nil, 0); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("consolidate_merge", func(t *testing.T) {
		c := cons(t)
		u := user(t)
		add := func(text string, vec []float32, scope, bot, source string, imp int, tags ...string) string {
			time.Sleep(3 * time.Millisecond) // distinct updated_at
			return mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: text, Embedding: vec, EmbedModel: "m",
				Scope: scope, BotID: bot, Source: source, Importance: imp, Tags: tags})
		}
		const near = 0.935
		// 1. same scope, both agent: the older is superseded by the newer.
		old := add("shared old phrasing", angleVec(0, 1), "", "", "", 2, "x")
		nw := add("shared new phrasing", angleVec(0, near), "", "", "", 4, "y")
		// 2. a bot's private near-duplicate of a shared memory is NOT merged,
		//    nor are two bots' (different scopes), but one bot's own are.
		pa := add("a private phrasing", angleVec(10, 1), contracts.MemScopeBot, "botA", "", 3)
		pa2 := add("a private rephrasing", angleVec(10, near), contracts.MemScopeBot, "botA", "", 3)
		pb := add("b private phrasing", angleVec(10, near), contracts.MemScopeBot, "botB", "", 3)
		sh := add("shared twin of a private", angleVec(10, near), "", "", "", 3)
		// 3. different embedding model: never compared.
		other := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "other model phrasing", Embedding: angleVec(20, 1), EmbedModel: "m2"})
		other2 := mustAdd(t, contracts.Memory{UserID: u, Kind: contracts.MemFact, Text: "other model rephrasing", Embedding: angleVec(20, near), EmbedModel: "m3"})
		// 4. user vs agent: the user memory wins even though it is older.
		um := add("user stated phrasing", angleVec(30, 1), "", "", contracts.MemSourceWeb, 2, "u")
		ag := add("agent restated phrasing", angleVec(30, near), "", "", contracts.MemSourceAgent, 5, "a")
		// 5. two user memories are left alone.
		u1 := add("user first phrasing", angleVec(40, 1), "", "", contracts.MemSourceWeb, 3)
		u2 := add("user second phrasing", angleVec(40, near), "", "", contracts.MemSourceUser, 3)
		// 6. not near enough.
		f1 := add("far one", angleVec(50, 1), "", "", "", 3)
		f2 := add("far two", angleVec(50, 0.8), "", "", "", 3)

		rep, err := c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Merged != 3 || rep.Retired != 0 || rep.Decayed != 0 {
			t.Fatalf("report = %+v", rep)
		}
		if m := get(t, u, old); m.ValidTo == 0 || m.SupersededBy != nw {
			t.Fatalf("older not superseded by the newer: %+v", m)
		}
		if m := get(t, u, nw); m.ValidTo != 0 || m.Importance != 4 || len(m.Tags) != 2 || m.Tags[0] != "y" || m.Tags[1] != "x" {
			t.Fatalf("winner = %+v", m)
		}
		if m := get(t, u, pa); m.ValidTo == 0 || m.SupersededBy != pa2 {
			t.Fatalf("same-bot merge: %+v", m)
		}
		for _, id := range []string{pa2, pb, sh, other, other2, f1, f2, u1, u2} {
			if m := get(t, u, id); m.ValidTo != 0 {
				t.Fatalf("%s must stay current: %+v", m.Text, m)
			}
		}
		if m := get(t, u, ag); m.ValidTo == 0 || m.SupersededBy != um {
			t.Fatalf("agent duplicate of a user memory kept: %+v", m)
		}
		if m := get(t, u, um); m.ValidTo != 0 || m.Importance != 5 || m.Source != contracts.MemSourceWeb {
			t.Fatalf("user winner = %+v", m)
		}
		// Idempotent.
		rep, err = c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{})
		if err != nil || rep != (contracts.ConsolidateReport{}) {
			t.Fatalf("second run = %+v %v", rep, err)
		}
		// Superseded rows leave recall; the winner stays findable.
		res, _ := st.SearchMemories(ctx, u, "shared phrasing", nil, contracts.MemorySearch{})
		if has(res, old) || !has(res, nw) {
			t.Fatalf("recall after merge = %v", ids(res))
		}
	})

	t.Run("consolidate_decay_and_retire", func(t *testing.T) {
		c := cons(t)
		u := user(t)
		add := func(kind, text, source string, imp int) string {
			return mustAdd(t, contracts.Memory{UserID: u, Kind: kind, Text: text, Source: source, Importance: imp})
		}
		resLow := add(contracts.MemResult, "low value result", "", 1)
		noteLow := add(contracts.MemNote, "low value note", contracts.MemSourceTaskSummary, 2)
		fact := add(contracts.MemFact, "an ordinary fact", "", 3)
		resHigh := add(contracts.MemResult, "a valuable result", "", 4)
		userFact := add(contracts.MemResult, "what the user said", contracts.MemSourceWeb, 2)
		used := add(contracts.MemFact, "recently recalled fact", "", 3)

		const day = int64(24 * 60 * 60 * 1000)
		now := time.Now().UnixMilli()
		if err := c.TouchMemories(ctx, u, []string{used}, now+35*day); err != nil {
			t.Fatal(err)
		}
		imp := func(id string) int { return get(t, u, id).Importance }

		// +40 days: decay only (not 90 days idle yet); the user's and the
		// recently used memory are spared; importance never goes below 1.
		rep, err := c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{Now: now + 40*day})
		if err != nil || rep != (contracts.ConsolidateReport{Decayed: 3}) {
			t.Fatalf("+40d = %+v %v", rep, err)
		}
		if imp(resLow) != 1 || imp(noteLow) != 1 || imp(fact) != 2 || imp(resHigh) != 3 || imp(userFact) != 2 || imp(used) != 3 {
			t.Fatalf("importances after +40d: %d %d %d %d %d %d", imp(resLow), imp(noteLow), imp(fact), imp(resHigh), imp(userFact), imp(used))
		}
		// Idempotent: decays at most once per DecayAfter.
		rep, _ = c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{Now: now + 40*day})
		if rep != (contracts.ConsolidateReport{}) {
			t.Fatalf("second +40d run = %+v", rep)
		}
		rep, _ = c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{Now: now + 60*day})
		if rep != (contracts.ConsolidateReport{}) {
			t.Fatalf("+60d (within DecayAfter of the last decay) = %+v", rep)
		}
		// +75 days: a second decay step for what is still above 1 (fact, resHigh,
		// and the recalled fact, idle 40 days now).
		rep, _ = c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{Now: now + 75*day})
		if rep != (contracts.ConsolidateReport{Decayed: 3}) || imp(fact) != 1 || imp(resHigh) != 2 || imp(used) != 2 {
			t.Fatalf("+75d = %+v (%d %d %d)", rep, imp(fact), imp(resHigh), imp(used))
		}
		// +100 days: stale agent result/note memories with importance <= 2 are
		// retired (valid_to set, no successor); facts and the user's stay.
		rep, _ = c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{Now: now + 100*day})
		if rep != (contracts.ConsolidateReport{Retired: 3}) {
			t.Fatalf("+100d = %+v", rep)
		}
		for _, id := range []string{resLow, noteLow, resHigh} {
			if m := get(t, u, id); m.ValidTo == 0 || m.SupersededBy != "" {
				t.Fatalf("%s not retired: %+v", m.Text, m)
			}
		}
		for _, id := range []string{fact, userFact, used} {
			if m := get(t, u, id); m.ValidTo != 0 {
				t.Fatalf("%s retired: %+v", m.Text, m)
			}
		}
		rep, _ = c.ConsolidateMemories(ctx, u, contracts.ConsolidateOpts{Now: now + 100*day})
		if rep != (contracts.ConsolidateReport{}) {
			t.Fatalf("second +100d run = %+v", rep)
		}
		// Owner scope: another user's run never touches these rows.
		if _, err := c.ConsolidateMemories(ctx, user(t), contracts.ConsolidateOpts{Now: now + 500*day}); err != nil {
			t.Fatal(err)
		}
		if m := get(t, u, fact); m.ValidTo != 0 || m.Importance != 1 {
			t.Fatalf("another user's consolidation changed %+v", m)
		}
		if _, err := c.ConsolidateMemories(ctx, "", contracts.ConsolidateOpts{}); err == nil {
			t.Fatal("empty user id accepted")
		}
	})
}
