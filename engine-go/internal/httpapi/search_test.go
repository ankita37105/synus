package httpapi

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestSearchMessages_FindsEscapesAndIsolates(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("search@example.com")
	other := b.register("search2@example.com")
	uid, oid := userOfTok(t, b, tok), userOfTok(t, b, other)
	ctx := context.Background()
	th, _ := b.st.CreateThread(ctx, uid, contracts.Thread{Title: "Deploy notes", BotID: "bot1"})
	oth, _ := b.st.CreateThread(ctx, oid, contracts.Thread{Title: "Secret"})
	now := time.Now()
	save := func(u, tid, id, role, text string, ago time.Duration) {
		t.Helper()
		if err := b.st.SaveMessage(ctx, u, contracts.Message{ID: id, ThreadID: tid, Role: role, Content: text, CreatedAt: now.Add(-ago)}); err != nil {
			t.Fatal(err)
		}
	}
	save(uid, th.ID, "m1", "user", "Please Deploy the staging app", 3*time.Minute)
	save(uid, th.ID, "m2", "assistant", "Deployed. 100% done_ok", 2*time.Minute)
	save(uid, th.ID, "m3", "system", "deploy system line", time.Minute)
	save(uid, th.ID, "m4", "user", "unrelated", time.Minute)
	save(oid, oth.ID, "x1", "user", "deploy the secret thing", time.Minute)

	hits := func(tk, q string) []any {
		t.Helper()
		return b.must(200, b.call("GET", "/api/search/messages?q="+q, tk, nil), "search")["results"].([]any)
	}
	got := hits(tok, "deploy")
	if len(got) != 2 {
		t.Fatalf("hits = %v", got)
	}
	h := got[0].(map[string]any)
	if h["message_id"] != "m2" || h["thread_id"] != th.ID || h["thread_title"] != "Deploy notes" || h["bot_id"] != "bot1" || h["role"] != "assistant" {
		t.Fatalf("first hit = %v", h)
	}
	m := h["matches"].([]any)[0].([]any)
	sn := h["snippet"].(string)
	if sn[int(m[0].(float64)):int(m[1].(float64))] != "Deploy" {
		t.Fatalf("offsets %v into %q", m, sn)
	}
	// LIKE wildcards are literal; multi-word is AND.
	if n := len(hits(tok, "100%25")); n != 1 {
		t.Fatalf("%% hits = %d", n)
	}
	if n := len(hits(tok, "done_ok")); n != 1 {
		t.Fatalf("_ hits = %d", n)
	}
	if n := len(hits(tok, "staging+app")); n != 1 {
		t.Fatalf("and hits = %d", n)
	}
	if n := len(hits(tok, "staging+nope")); n != 0 {
		t.Fatalf("and miss = %d", n)
	}
	if n := len(hits(tok, "")); n != 0 {
		t.Fatalf("empty = %d", n)
	}
	if n := len(b.must(200, b.call("GET", "/api/search/messages?q=deploy&limit=1", tok, nil), "limit")["results"].([]any)); n != 1 {
		t.Fatalf("limit hits = %d", n)
	}
	// Isolation both ways.
	for _, x := range hits(other, "deploy") {
		if x.(map[string]any)["message_id"] != "x1" {
			t.Fatalf("other user saw %v", x)
		}
	}
	if n := len(hits(other, "staging")); n != 0 {
		t.Fatalf("other user found my message: %d", n)
	}
	b.wantErr(400, "invalid_limit", b.call("GET", "/api/search/messages?q=a&limit=x", tok, nil), "bad limit")
	b.wantErr(401, "unauthorized", b.call("GET", "/api/search/messages?q=a", "", nil), "anonymous")
}

func TestBuildSnippet_OffsetsAreUTF16(t *testing.T) {
	text, ms := contracts.BuildSnippet("😀 héllo   World, WORLD", []string{"world"})
	if len(ms) != 1 { // second WORLD is also a match, but they are separate spans
		if len(ms) != 2 {
			t.Fatalf("matches = %v", ms)
		}
	}
	u := []rune(text)
	_ = u
	if !strings.HasPrefix(text, "😀 héllo World") {
		t.Fatalf("text = %q", text)
	}
	// 😀 is 2 UTF-16 units: "😀 héllo " = 2+1+5+1 = 9
	if ms[0] != [2]int{9, 14} {
		t.Fatalf("offsets = %v", ms)
	}
}

func TestAcquireSearch_CapsInFlight(t *testing.T) {
	r1, ok1 := acquireSearch("u-cap")
	r2, ok2 := acquireSearch("u-cap")
	if !ok1 || !ok2 {
		t.Fatal("first two must be admitted")
	}
	if _, ok := acquireSearch("u-cap"); ok {
		t.Fatal("third concurrent search admitted")
	}
	if _, ok := acquireSearch("u-other"); !ok {
		t.Fatal("other user blocked")
	}
	r1()
	r3, ok := acquireSearch("u-cap")
	if !ok {
		t.Fatal("slot not released")
	}
	r2()
	r3()
}

func TestSearchMessages_ShortTermsAndRateLimit(t *testing.T) {
	b := newBotHarness(t)
	tok := b.register("search3@example.com")
	for _, q := range []string{"a", "%25", "_", "a+b"} {
		if n := len(b.must(200, b.call("GET", "/api/search/messages?q="+q, tok, nil), "short")["results"].([]any)); n != 0 {
			t.Fatalf("q=%q hits = %d", q, n)
		}
	}
	limited := false
	for i := 0; i < searchMax+2; i++ {
		if r := b.call("GET", "/api/search/messages?q=deploy", tok, nil); r.Code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("never rate limited")
	}
}

func TestAcquireSearch_CapHoldsUnderConcurrency(t *testing.T) {
	var cur, peak, admitted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 200; k++ {
				rel, ok := acquireSearch("u-race")
				if !ok {
					continue
				}
				admitted.Add(1)
				n := cur.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				cur.Add(-1)
				rel()
				rel() // double release must be harmless
			}
		}()
	}
	wg.Wait()
	if peak.Load() > searchMaxInFlight {
		t.Fatalf("peak in-flight = %d, cap %d", peak.Load(), searchMaxInFlight)
	}
	if admitted.Load() == 0 {
		t.Fatal("nothing admitted")
	}
	searchInFlightMu.Lock()
	defer searchInFlightMu.Unlock()
	if _, left := searchInFlight["u-race"]; left {
		t.Fatal("counter entry leaked")
	}
}

func TestSearchTimedOut(t *testing.T) {
	if !searchTimedOut(context.DeadlineExceeded) || !searchTimedOut(errors.New("ERROR: canceling statement due to statement timeout (SQLSTATE 57014)")) {
		t.Fatal("timeouts not detected")
	}
	if searchTimedOut(errors.New("boom")) {
		t.Fatal("false positive")
	}
}
