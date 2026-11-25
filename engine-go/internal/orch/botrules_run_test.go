package orch

import (
	"context"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch/botrun"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/wire"
)

// rulesFake adds GetBotRules (Phase 4) to botFake; the other BotRuleStore
// methods are never called by buildRun.
type rulesFake struct {
	*botFake
	contracts.BotRuleStore // nil: only GetBotRules is used
	rules                  map[string]string
}

func (r *rulesFake) GetBotRules(_ context.Context, userID, botID string) (contracts.BotRules, error) {
	return contracts.BotRules{UserID: userID, BotID: botID, Rules: r.rules[botID], Reviewer: contracts.ReviewerOff}, nil
}

func TestBuildRun_BotRulesReachTheNode(t *testing.T) {
	st, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	bf := newBotFake(st)
	rf := &rulesFake{botFake: bf, rules: map[string]string{"ada": "  Never email anyone outside example.com.  "}}
	e := newEnvWith(t, rf)
	e.o.rollover = botrun.Policy{}
	n := e.node("a", nodeOpt{})
	e.setCaps(n, wire.CapSteer, wire.CapBots)
	ada := e.ada(bf)
	task := e.chat(n, "", "draft the update")
	task.BotID = ada.ID

	run := e.build(task)
	if run.Bot == nil || run.Bot.Rules != "Never email anyone outside example.com." {
		t.Fatalf("run.bot = %+v", run.Bot)
	}
	// No rules saved: the field stays empty.
	rf.rules = map[string]string{}
	if run := e.build(task); run.Bot == nil || run.Bot.Rules != "" {
		t.Fatalf("empty rules: %+v", run.Bot)
	}
}
