package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

// usageLLM answers a fixed text and reports fixed token usage.
type usageLLM struct{ text string }

func (u *usageLLM) Stream(_ context.Context, _ llm.Request, _ func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	return llm.Message{Role: "assistant", Content: u.text}, llm.Usage{InputTokens: 120, OutputTokens: 45}, nil
}
func (u *usageLLM) ListModels(context.Context) ([]string, error) { return nil, nil }

func TestParseBotDraftSanitizes(t *testing.T) {
	d, err := parseBotDraft(`{"name":"Ju\u202eni\u200bper\u0007","label":"In\nbox\u2066","instructions":"  You triage.\u202e\nBe brief.\u200b\tOK\u0000 ","shape":"orb","color":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "Juniper" || d.Label != "In box" || d.Instructions != "You triage.\nBe brief.\tOK" {
		t.Fatalf("not sanitized: %q %q %q", d.Name, d.Label, d.Instructions)
	}
	if _, err := parseBotDraft(`{"name":"\u200b\u202e","instructions":"x","shape":"orb","color":1}`); err == nil {
		t.Error("invisible-only name accepted")
	}
	if _, err := parseBotDraft(`{"name":"A","instructions":"\u200b\u0001","shape":"orb","color":1}`); err == nil {
		t.Error("invisible-only instructions accepted")
	}
	// length is checked after stripping
	if d, err = parseBotDraft(`{"name":"` + strings.Repeat(`a\u200b`, 32) + `","instructions":"x","shape":"orb","color":1}`); err != nil || len(d.Name) != 32 {
		t.Errorf("stripped length: %v %q", err, d.Name)
	}
	if _, err := parseBotDraft(`{"name":"` + strings.Repeat(`a\u200b`, 33) + `","instructions":"x","shape":"orb","color":1}`); err == nil {
		t.Error("33 visible chars accepted")
	}
}

func TestBotDraftUsageAndBudget(t *testing.T) {
	keys := &multiKeys{
		clients: map[string]llm.Client{"kA": &usageLLM{text: goodDraft}},
		models:  map[string][]string{"kA": {"gpt-5-mini"}},
	}
	e := autoE2E(t, keys)
	tok := e.user("botdraft-budget@example.com")
	uid := e.uidOf(tok)
	e.hubKey(uid, "kA", "openai")

	old := nodeLLMBudgetFn
	nodeLLMBudgetFn = func() int { return 2 }
	defer func() { nodeLLMBudgetFn = old }()

	for i := 0; i < 2; i++ {
		if code, _ := e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "triage my inbox"}); code != 200 {
			t.Fatalf("draft %d: %d", i, code)
		}
	}
	us, ok := any(e.st).(contracts.BotUsageStore)
	if !ok {
		t.Fatal("store has no usage ledger")
	}
	day := time.Now().UTC().Format("2006-01-02")
	rows, err := us.BotUsage(context.Background(), uid, "", day, day)
	if err != nil || len(rows) != 1 || rows[0].Requests != 2 || rows[0].TokensIn != 240 || rows[0].TokensOut != 90 {
		t.Fatalf("ledger = %+v %v", rows, err)
	}
	// over the daily budget: 503 draft_unavailable, no model call
	code, m := e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "triage my inbox"})
	if code != 503 {
		t.Fatalf("over budget: %d %v", code, m)
	}
	rows, _ = us.BotUsage(context.Background(), uid, "", day, day)
	if len(rows) != 1 || rows[0].TokensIn != 240 {
		t.Fatalf("refused call was metered: %+v", rows)
	}
}

const goodDraft = "```json\n{\"name\":\"Juniper\",\"label\":\"Inbox\",\"instructions\":\"You triage the inbox.\",\"shape\":\"hex\",\"color\":5}\n```"

func TestParseBotDraft(t *testing.T) {
	d, err := parseBotDraft(goodDraft)
	if err != nil || d.Name != "Juniper" || d.Shape != "hex" || d.Color != 5 {
		t.Fatalf("good: %+v %v", d, err)
	}
	if d, err = parseBotDraft(`{"name":"A","label":"","instructions":"x","shape":"Orb","color":"teal"}`); err != nil || d.Color != 5 || d.Shape != "orb" {
		t.Fatalf("color name: %+v %v", d, err)
	}
	bad := map[string]string{
		"prose":        "sure thing",
		"no name":      `{"name":"","instructions":"x","shape":"orb","color":1}`,
		"long name":    `{"name":"` + strings.Repeat("a", 33) + `","instructions":"x","shape":"orb","color":1}`,
		"long label":   `{"name":"A","label":"` + strings.Repeat("a", 25) + `","instructions":"x","shape":"orb","color":1}`,
		"no instr":     `{"name":"A","instructions":"","shape":"orb","color":1}`,
		"long instr":   `{"name":"A","instructions":"` + strings.Repeat("a", 2001) + `","shape":"orb","color":1}`,
		"shape":        `{"name":"A","instructions":"x","shape":"cube","color":1}`,
		"color range":  `{"name":"A","instructions":"x","shape":"orb","color":11}`,
		"color name":   `{"name":"A","instructions":"x","shape":"orb","color":"mauve"}`,
		"color absent": `{"name":"A","instructions":"x","shape":"orb"}`,
	}
	for k, v := range bad {
		if _, err := parseBotDraft(v); err == nil {
			t.Errorf("%s: accepted", k)
		}
	}
}

func TestBotDraftEndpoint(t *testing.T) {
	good := &recLLM{text: goodDraft}
	keys := &multiKeys{
		clients: map[string]llm.Client{"kA": good},
		models:  map[string][]string{"kA": {"gpt-5-mini"}},
	}
	e := autoE2E(t, keys)
	tok := e.user("botdraft@example.com")

	// no key yet: 503 so the panel uses its keyword draft
	if code, _ := e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "triage my inbox"}); code != 503 {
		t.Fatalf("no key: %d", code)
	}
	e.hubKey(e.uidOf(tok), "kA", "openai")

	code, m := e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "triage my inbox"})
	e.expectStatus(200, "", code, m, "draft")
	if m["name"] != "Juniper" || m["label"] != "Inbox" || m["shape"] != "hex" || m["color"] != float64(5) {
		t.Fatalf("draft = %v", m)
	}

	if code, _ = e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "  "}); code != 400 {
		t.Fatalf("empty goal: %d", code)
	}
	if code, _ = e.do("POST", "/api/bots/draft", "", map[string]any{"goal": "x"}); code != 401 {
		t.Fatalf("anon: %d", code)
	}

	// a model that answers with junk: 503
	good.mu.Lock()
	good.text = "I cannot do that"
	good.mu.Unlock()
	if code, _ = e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "triage my inbox"}); code != 503 {
		t.Fatalf("junk: %d", code)
	}

	// modest per-user limit
	limited := false
	for i := 0; i < botDraftMax+2; i++ {
		if c, _ := e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "x"}); c == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("never rate limited")
	}
}

// A 503 with no model to call does not use up the user's daily budget.
func TestBotDraftNoModelDoesNotCharge(t *testing.T) {
	keys := &multiKeys{
		clients: map[string]llm.Client{"kA": &usageLLM{text: goodDraft}},
		models:  map[string][]string{"kA": {"gpt-5-mini"}},
	}
	e := autoE2E(t, keys)
	tok := e.user("botdraft-nocharge@example.com")
	uid := e.uidOf(tok)

	old := nodeLLMBudgetFn
	nodeLLMBudgetFn = func() int { return 1 }
	defer func() { nodeLLMBudgetFn = old }()

	for i := 0; i < 3; i++ {
		if code, _ := e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "triage my inbox"}); code != 503 {
			t.Fatalf("no key %d: %d", i, code)
		}
	}
	e.hubKey(uid, "kA", "openai")
	if code, m := e.do("POST", "/api/bots/draft", tok, map[string]any{"goal": "triage my inbox"}); code != 200 {
		t.Fatalf("budget was burnt by 503s: %d %v", code, m)
	}
}
