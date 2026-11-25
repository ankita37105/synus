package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

var gatewayCaps = []string{wire.CapAgentAPI, wire.CapAgentConfig, wire.CapGatewayBots}

func gatewayEntries(t *testing.T, cn *configNode) map[string]wire.GatewayBotEntry {
	t.Helper()
	vals, _ := cn.snapshot()
	var m map[string]wire.GatewayBotEntry
	if err := json.Unmarshal(vals[wire.GatewayBotsKey], &m); err != nil {
		t.Fatalf("synus.gateway_bots = %s: %v", vals[wire.GatewayBotsKey], err)
	}
	return m
}

func TestGatewayBots_ChooseAndPush(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	bs, ok := e.st.(contracts.BotStore)
	rs, ok2 := e.st.(contracts.BotRuleStore)
	if _, ok3 := e.st.(contracts.GatewayBotStore); !ok || !ok2 || !ok3 {
		t.Skip("store has no bots / gateway bots")
	}
	ctx := context.Background()
	tok := e.user("a@example.com")
	uid := userIDOf(t, e, tok)
	node := adminNodeUp(t, e, tok, "vps", gatewayCaps)
	cn := &configNode{values: map[string]json.RawMessage{}}
	cn.serve(node)
	base := "/api/nodes/" + node.id + "/gateway-bots"

	if _, err := bs.DefaultBot(ctx, uid); err != nil {
		t.Fatal(err)
	}
	ada, err := bs.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Ada", Label: "Engineer", Instructions: "Review pull requests."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SaveBotRules(ctx, contracts.BotRules{UserID: uid, BotID: ada.ID, Rules: "Never push to main."}); err != nil {
		t.Fatal(err)
	}

	// Nothing chosen: every chat app answers as the default bot.
	code, m := e.do("GET", base, tok, nil)
	e.expectStatus(200, "", code, m, "get")
	if m["supported"] != true {
		t.Fatalf("supported = %v", m["supported"])
	}
	for _, p := range m["platforms"].([]any) {
		row := p.(map[string]any)
		if row["chosen"] != false || row["bot_id"] == "" || row["bot_id"] == ada.ID {
			t.Fatalf("default row = %v", row)
		}
	}
	if len(m["platforms"].([]any)) != 3 {
		t.Fatalf("platforms = %v", m["platforms"])
	}

	// Choose Ada for Telegram: stored, pushed, with her name, job and rules.
	code, m = e.do("PUT", base, tok, map[string]any{"platform": "telegram", "bot_id": ada.ID})
	e.expectStatus(200, "", code, m, "put")
	if m["push"].(map[string]any)["state"] != "pushed" {
		t.Fatalf("push = %v", m["push"])
	}
	got := gatewayEntries(t, cn)
	tg, has := got["telegram"]
	if !has || tg.ID != ada.ID || tg.Name != "Ada" || tg.Label != "Engineer" || tg.Instructions != "Review pull requests." || tg.Rules != "Never push to main." {
		t.Fatalf("telegram entry = %+v", tg)
	}
	if _, has := got["slack"]; has {
		t.Fatalf("a chat app on the default bot got an entry: %v", got)
	}
	rows := m["platforms"].([]any)
	if r := rows[0].(map[string]any); r["platform"] != "telegram" || r["bot_id"] != ada.ID || r["chosen"] != true || r["bot_name"] != "Ada" {
		t.Fatalf("telegram row = %v", r)
	}

	// Slack too (a second platform, same bot), then Ada's job changes: re-pushed to the node.
	code, m = e.do("PUT", base, tok, map[string]any{"platform": "slack", "bot_id": ada.ID})
	e.expectStatus(200, "", code, m, "put slack")
	if got = gatewayEntries(t, cn); got["slack"].ID != ada.ID || got["telegram"].ID != ada.ID {
		t.Fatalf("entries = %+v", got)
	}
	newJob := "Triage issues."
	if _, err := bs.UpdateBot(ctx, uid, ada.ID, contracts.BotPatch{Instructions: &newJob}); err != nil {
		t.Fatal(err)
	}
	s := &server{deps: Deps{Store: e.st, Link: e.link}}
	s.pushGatewayBots(ctx, uid)
	eventually(t, "re-push", func() bool {
		vals, _ := cn.snapshot()
		return strings.Contains(string(vals[wire.GatewayBotsKey]), "Triage issues.")
	})

	// Back to the default: the entry disappears.
	code, m = e.do("PUT", base, tok, map[string]any{"platform": "telegram", "bot_id": ""})
	e.expectStatus(200, "", code, m, "clear")
	if got = gatewayEntries(t, cn); len(got) != 1 || got["slack"].ID != ada.ID {
		t.Fatalf("after clear = %+v", got)
	}

	// An archived bot answers as the default bot again.
	yes := true
	if _, err := bs.UpdateBot(ctx, uid, ada.ID, contracts.BotPatch{Archived: &yes}); err != nil {
		t.Fatal(err)
	}
	code, m = e.do("GET", base, tok, nil)
	e.expectStatus(200, "", code, m, "get after archive")
	for _, p := range m["platforms"].([]any) {
		if row := p.(map[string]any); row["bot_id"] == ada.ID || row["chosen"] != false {
			t.Fatalf("archived bot still answers: %v", row)
		}
	}
	// ... and cannot be chosen.
	code, m = e.do("PUT", base, tok, map[string]any{"platform": "discord", "bot_id": ada.ID})
	e.expectStatus(404, "not_found", code, m, "archived choice")
}

func TestGatewayBots_Validation(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	bs, ok := e.st.(contracts.BotStore)
	if _, ok2 := e.st.(contracts.GatewayBotStore); !ok || !ok2 {
		t.Skip("store has no bots / gateway bots")
	}
	ctx := context.Background()
	tokA := e.user("a@example.com")
	tokB := e.user("b@example.com")
	uidB := userIDOf(t, e, tokB)
	node := adminNodeUp(t, e, tokA, "vps", gatewayCaps)
	cn := &configNode{values: map[string]json.RawMessage{}}
	cn.serve(node)
	base := "/api/nodes/" + node.id + "/gateway-bots"

	theirs, err := bs.CreateBot(ctx, contracts.Bot{UserID: uidB, Name: "Theirs"})
	if err != nil {
		t.Fatal(err)
	}
	code, m := e.do("PUT", base, tokA, map[string]any{"platform": "telegram", "bot_id": theirs.ID})
	e.expectStatus(404, "not_found", code, m, "another user's bot")
	code, m = e.do("PUT", base, tokA, map[string]any{"platform": "irc", "bot_id": theirs.ID})
	e.expectStatus(400, "invalid_platform", code, m, "unknown platform")
	// Another user's server: 404 for both routes.
	code, m = e.do("GET", base, tokB, nil)
	e.expectStatus(404, "node_not_found", code, m, "foreign node get")
	code, m = e.do("PUT", base, tokB, map[string]any{"platform": "telegram", "bot_id": ""})
	e.expectStatus(404, "node_not_found", code, m, "foreign node put")
	// The raw key is hub-managed: the generic config route refuses it.
	code, m = e.do("PUT", "/api/nodes/"+node.id+"/agent-config", tokA, map[string]any{"values": map[string]any{wire.GatewayBotsKey: map[string]any{}}})
	e.expectStatus(403, wire.CodeNotAllowed, code, m, "raw key")
	if _, sets := cn.snapshot(); sets != 0 {
		t.Fatalf("a refused request reached the node: %d sets", sets)
	}
}

// An old link (no CapGatewayBots) keeps working: the choice is saved, nothing is sent, the reply says why.
func TestGatewayBots_OldLinkDegrades(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	bs, ok := e.st.(contracts.BotStore)
	gs, ok2 := e.st.(contracts.GatewayBotStore)
	if !ok || !ok2 {
		t.Skip("store has no bots / gateway bots")
	}
	ctx := context.Background()
	tok := e.user("a@example.com")
	uid := userIDOf(t, e, tok)
	node := adminNodeUp(t, e, tok, "vps", []string{wire.CapAgentAPI, wire.CapAgentConfig})
	cn := &configNode{values: map[string]json.RawMessage{}}
	cn.serve(node)
	base := "/api/nodes/" + node.id + "/gateway-bots"
	if _, err := bs.DefaultBot(ctx, uid); err != nil {
		t.Fatal(err)
	}
	ada, err := bs.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	code, m := e.do("PUT", base, tok, map[string]any{"platform": "discord", "bot_id": ada.ID})
	e.expectStatus(200, "", code, m, "put")
	if m["push"].(map[string]any)["state"] != "old_link" || m["supported"] != false {
		t.Fatalf("reply = %v", m)
	}
	if rows, _ := gs.ListGatewayBots(ctx, uid, node.id); len(rows) != 1 || rows[0].BotID != ada.ID {
		t.Fatalf("choice not saved: %v", rows)
	}
	if _, sets := cn.snapshot(); sets != 0 {
		t.Fatalf("an old link was sent synus.gateway_bots: %d sets", sets)
	}
	// Slack on/off still goes through the generic config route (the link refuses it itself).
	code, m = e.do("PUT", "/api/nodes/"+node.id+"/agent-config", tok, map[string]any{"values": map[string]any{"platforms.slack.enabled": true}})
	e.expectStatus(200, "", code, m, "slack enable")
}

func TestGatewayBots_MemoryScope(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	bs, ok := e.st.(contracts.BotStore)
	gs, ok2 := e.st.(contracts.GatewayBotStore)
	if !ok || !ok2 {
		t.Skip("store has no bots / gateway bots")
	}
	ctx := context.Background()
	tok := e.user("a@example.com")
	uid := userIDOf(t, e, tok)
	node := adminNodeUp(t, e, tok, "vps", gatewayCaps)
	n, err := e.st.GetNode(ctx, uid, node.id)
	if err != nil {
		t.Fatal(err)
	}
	def, err := bs.DefaultBot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	ada, _ := bs.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Ada"})
	bob, _ := bs.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Bob"})
	if err := gs.SetGatewayBot(ctx, uid, n.ID, "telegram", ada.ID); err != nil {
		t.Fatal(err)
	}
	s := &server{deps: Deps{Store: e.st, Link: e.link}}
	if got := s.gatewayBotScope(ctx, n, ada.ID); got != ada.ID {
		t.Fatalf("chosen bot refused: %q", got)
	}
	if got := s.gatewayBotScope(ctx, n, def.ID); got != def.ID {
		t.Fatalf("default bot refused: %q", got)
	}
	if got := s.gatewayBotScope(ctx, n, bob.ID); got != "" {
		t.Fatalf("a bot no chat app answers as was accepted: %q", got)
	}
	// Another server's choice does not open Ada here.
	other := n
	other.ID = "some-other-node"
	if got := s.gatewayBotScope(ctx, other, ada.ID); got != "" {
		t.Fatalf("another server's choice accepted: %q", got)
	}
	// A call without a task and with that bot is scoped to it; without the bot it stays shared-only.
	if b, ok := s.memRunBot(ctx, memCaller{node: n, gwBot: ada.ID}); !ok || b.ID != ada.ID {
		t.Fatalf("memRunBot with gateway bot = %v %v", b.ID, ok)
	}
	if _, ok := s.memRunBot(ctx, memCaller{node: n}); ok {
		t.Fatal("a call with no task and no bot resolved a bot")
	}
}
