package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// GatewayBotTestStore is what the gateway bot suite needs.
type GatewayBotTestStore interface {
	contracts.Store
	contracts.GatewayBotStore
}

// RunGatewayBots runs the Phase 7 gateway bot choice suite against st.
func RunGatewayBots(t *testing.T, st GatewayBotTestStore) {
	ctx := context.Background()
	n := 0
	user := func(t *testing.T) string {
		t.Helper()
		n++
		u, err := st.CreateUser(ctx, fmt.Sprintf("gwbot%d-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	t.Run("SetListReplaceDelete", func(t *testing.T) {
		u := user(t)
		if l, err := st.ListGatewayBots(ctx, u, ""); err != nil || len(l) != 0 {
			t.Fatalf("empty list = %v, %v", l, err)
		}
		if err := st.SetGatewayBot(ctx, u, "n1", "telegram", "botA"); err != nil {
			t.Fatal(err)
		}
		if err := st.SetGatewayBot(ctx, u, "n1", "slack", "botB"); err != nil {
			t.Fatal(err)
		}
		if err := st.SetGatewayBot(ctx, u, "n2", "telegram", "botC"); err != nil {
			t.Fatal(err)
		}
		// replace
		if err := st.SetGatewayBot(ctx, u, "n1", "telegram", "botD"); err != nil {
			t.Fatal(err)
		}
		all, err := st.ListGatewayBots(ctx, u, "")
		if err != nil || len(all) != 3 {
			t.Fatalf("all = %v, %v", all, err)
		}
		one, err := st.ListGatewayBots(ctx, u, "n1")
		if err != nil || len(one) != 2 {
			t.Fatalf("n1 = %v, %v", one, err)
		}
		got := map[string]string{}
		for _, g := range one {
			if g.UserID != u || g.NodeID != "n1" || g.UpdatedAt.IsZero() {
				t.Fatalf("bad row %+v", g)
			}
			got[g.Platform] = g.BotID
		}
		if got["telegram"] != "botD" || got["slack"] != "botB" {
			t.Fatalf("n1 choices = %v", got)
		}
		if err := st.DeleteGatewayBot(ctx, u, "n1", "telegram"); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteGatewayBot(ctx, u, "n1", "telegram"); err != nil {
			t.Fatalf("deleting twice must not fail: %v", err)
		}
		if one, _ = st.ListGatewayBots(ctx, u, "n1"); len(one) != 1 || one[0].Platform != "slack" {
			t.Fatalf("after delete = %v", one)
		}
	})
	t.Run("UsersAreIsolated", func(t *testing.T) {
		a, b := user(t), user(t)
		if err := st.SetGatewayBot(ctx, a, "shared-node", "discord", "botA"); err != nil {
			t.Fatal(err)
		}
		if l, err := st.ListGatewayBots(ctx, b, ""); err != nil || len(l) != 0 {
			t.Fatalf("b sees %v, %v", l, err)
		}
		if err := st.DeleteGatewayBot(ctx, b, "shared-node", "discord"); err != nil {
			t.Fatal(err)
		}
		if l, _ := st.ListGatewayBots(ctx, a, ""); len(l) != 1 {
			t.Fatalf("a lost its choice: %v", l)
		}
	})
	t.Run("RejectsBadInput", func(t *testing.T) {
		u := user(t)
		for _, c := range []struct{ node, platform, bot string }{
			{"", "telegram", "b"}, {"n", "irc", "b"}, {"n", "telegram", ""},
		} {
			err := st.SetGatewayBot(ctx, u, c.node, c.platform, c.bot)
			if !errors.Is(err, contracts.ErrInvalidTransition) {
				t.Fatalf("Set(%+v) = %v", c, err)
			}
		}
		if err := st.SetGatewayBot(ctx, "", "n", "telegram", "b"); err == nil {
			t.Fatal("empty user must fail")
		}
	})
}
