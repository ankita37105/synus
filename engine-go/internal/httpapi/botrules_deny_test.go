package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func TestDenyGlobClassifier(t *testing.T) {
	cases := map[string]string{
		"rm -rf *":                 "rm -rf *",
		"git push --force*":        "git push --force*",
		"  git   push  --force ":   "git push --force*",
		"sudo reboot":              "sudo reboot*",
		"curl * | sh":              "curl * | sh",
		"docker system prune":      "docker system prune*",
		"gmail_send":               "",
		"github__*":                "",
		"terminal":                 "",
		"send email":               "",
		"delete files":             "",
		"comment on pull requests": "",
		"":                         "",
	}
	for in, want := range cases {
		got, ok := denyGlob(in)
		if ok != (want != "") || got != want {
			t.Errorf("denyGlob(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	if got := botDenyGlobs([]string{"gmail_send", "rm -rf *", "send email", "git push --force"}); !reflect.DeepEqual(got, []string{"rm -rf *", "git push --force*"}) {
		t.Fatalf("botDenyGlobs = %v", got)
	}
}

func TestMergeBotDeny(t *testing.T) {
	// user wrote "curl * | sh" and "rm -rf *"; Synus owned "dd *" and "rm -rf *" was... the user's.
	deny, owned := mergeBotDeny([]string{"curl * | sh", "dd *", "rm -rf *"}, []string{"dd *"}, []string{"rm -rf *", "git push --force*"})
	if !reflect.DeepEqual(deny, []string{"curl * | sh", "rm -rf *", "git push --force*"}) || !reflect.DeepEqual(owned, []string{"git push --force*"}) {
		t.Fatalf("merge = %v / %v", deny, owned)
	}
	// Removing every block entry leaves exactly the user's entries.
	deny, owned = mergeBotDeny(deny, owned, nil)
	if !reflect.DeepEqual(deny, []string{"curl * | sh", "rm -rf *"}) || len(owned) != 0 {
		t.Fatalf("after removal = %v / %v", deny, owned)
	}
	// Cap: user entries first, ours dropped beyond the limit.
	many := make([]string, wire.MaxDenyEntries)
	for i := range many {
		many[i] = "x" + strings.Repeat("y", i%5) + string(rune('a'+i%26)) + " " + time.Duration(i).String()
	}
	deny, owned = mergeBotDeny(many, nil, []string{"rm -rf *"})
	if len(deny) != wire.MaxDenyEntries || len(owned) != 0 {
		t.Fatalf("cap: %d / %d", len(deny), len(owned))
	}
}

// configNode answers agent_config frames like a link: get returns its values,
// set replaces them (or is refused, like an old link).
type configNode struct {
	mu     sync.Mutex
	values map[string]json.RawMessage
	sets   []map[string]json.RawMessage
	oldRef bool // refuse sets with not_allowed
}

func (c *configNode) serve(n *fakeNode) {
	go func() {
		for f := range n.frames {
			if f.Type != wire.FrameAgentConfig {
				continue
			}
			var d wire.AgentConfigData
			_ = json.Unmarshal(f.Data, &d)
			c.mu.Lock()
			reply := map[string]any{"ref_id": f.ID, "ok": true}
			switch {
			case d.Op == "get":
				vals := map[string]json.RawMessage{}
				for k, v := range c.values {
					vals[k] = v
				}
				reply["values"] = vals
			case c.oldRef:
				reply = map[string]any{"ref_id": f.ID, "ok": false, "code": wire.CodeNotAllowed, "error": "that config key cannot be changed"}
			default:
				c.sets = append(c.sets, d.Values)
				for k, v := range d.Values {
					c.values[k] = v
				}
				applied := []string{}
				for k := range d.Values {
					applied = append(applied, k)
				}
				reply["applied"] = applied
			}
			c.mu.Unlock()
			n.send(wire.FrameAck, reply)
		}
	}()
}

func (c *configNode) snapshot() (map[string]json.RawMessage, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]json.RawMessage{}
	for k, v := range c.values {
		out[k] = v
	}
	return out, len(c.sets)
}

func TestBotDenyListPushedToNode(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	rs, ok := e.st.(contracts.BotRuleStore)
	bs, ok2 := e.st.(contracts.BotStore)
	if !ok || !ok2 {
		t.Skip("store has no BotRuleStore/BotStore")
	}
	ctx := context.Background()
	tok := e.user("a@example.com")
	uid := userIDOf(t, e, tok)
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	cn := &configNode{values: map[string]json.RawMessage{wire.ApprovalsDenyKey: json.RawMessage(`["curl * | sh"]`)}}
	cn.serve(node)
	s := &server{deps: Deps{Store: e.st, Link: e.link}}

	auto, err := bs.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Auto bot"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := bs.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Elsewhere", NodeID: "some-other-node"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SaveBotRules(ctx, contracts.BotRules{UserID: uid, BotID: auto.ID, Block: []string{"gmail_send", "rm -rf *", "send email"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SaveBotRules(ctx, contracts.BotRules{UserID: uid, BotID: other.ID, Block: []string{"git push --force*"}}); err != nil {
		t.Fatal(err)
	}

	s.syncBotDenyList(ctx, uid)
	vals, sets := cn.snapshot()
	if sets != 1 || string(vals[wire.ApprovalsDenyKey]) != `["curl * | sh","rm -rf *"]` || string(vals[wire.SynusBotDenyKey]) != `["rm -rf *"]` {
		t.Fatalf("after push: sets=%d deny=%s owned=%s", sets, vals[wire.ApprovalsDenyKey], vals[wire.SynusBotDenyKey])
	}

	// Unchanged: no second write (a write restarts the agent).
	s.syncBotDenyList(ctx, uid)
	if _, sets := cn.snapshot(); sets != 1 {
		t.Fatalf("unchanged list written again: %d sets", sets)
	}

	// Removing the block entry removes only Synus's copy.
	if _, err := rs.SaveBotRules(ctx, contracts.BotRules{UserID: uid, BotID: auto.ID, Block: []string{"gmail_send"}}); err != nil {
		t.Fatal(err)
	}
	s.syncBotDenyList(ctx, uid)
	vals, sets = cn.snapshot()
	if sets != 2 || string(vals[wire.ApprovalsDenyKey]) != `["curl * | sh"]` || string(vals[wire.SynusBotDenyKey]) != `[]` {
		t.Fatalf("after removal: sets=%d deny=%s owned=%s", sets, vals[wire.ApprovalsDenyKey], vals[wire.SynusBotDenyKey])
	}

	// An old link refuses the keys: logged, nothing breaks, no panic.
	cn.mu.Lock()
	cn.oldRef = true
	cn.mu.Unlock()
	if _, err := rs.SaveBotRules(ctx, contracts.BotRules{UserID: uid, BotID: auto.ID, Block: []string{"sudo reboot"}}); err != nil {
		t.Fatal(err)
	}
	s.syncBotDenyList(ctx, uid)
	if !strings.Contains(e.logs.String(), "does not support bot block lists") {
		t.Fatalf("old-link refusal not logged:\n%s", e.logs.String())
	}

	// The background entry point returns at once and still syncs.
	cn.mu.Lock()
	cn.oldRef = false
	cn.mu.Unlock()
	s.pushBotDenyList(ctx, uid)
	eventually(t, "background push", func() bool {
		vals, _ := cn.snapshot()
		return string(vals[wire.ApprovalsDenyKey]) == `["curl * | sh","sudo reboot*"]`
	})
}

// A node without CapAgentConfig is never sent agent_config.
func TestBotDenyListSkipsNodeWithoutCap(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	rs, ok := e.st.(contracts.BotRuleStore)
	bs, ok2 := e.st.(contracts.BotStore)
	if !ok || !ok2 {
		t.Skip("store has no BotRuleStore/BotStore")
	}
	ctx := context.Background()
	tok := e.user("a@example.com")
	uid := userIDOf(t, e, tok)
	node := adminNodeUp(t, e, tok, "vps", []string{wire.CapAgentAPI})
	b, err := bs.CreateBot(ctx, contracts.Bot{UserID: uid, Name: "Auto bot"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.SaveBotRules(ctx, contracts.BotRules{UserID: uid, BotID: b.ID, Block: []string{"rm -rf *"}}); err != nil {
		t.Fatal(err)
	}
	s := &server{deps: Deps{Store: e.st, Link: e.link}}
	s.syncBotDenyList(ctx, uid)
	select {
	case f := <-node.frames:
		if f.Type == wire.FrameAgentConfig {
			t.Fatal("agent_config sent to a node without the cap")
		}
	case <-time.After(200 * time.Millisecond):
	}
}
