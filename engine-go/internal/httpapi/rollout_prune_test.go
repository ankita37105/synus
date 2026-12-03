package httpapi

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/httpapi/accountstore"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/updates"
)

type pruneLink struct{}

func (pruneLink) IsOnline(string) bool { return false }
func (pruneLink) RequestAsync(string, string, any, time.Duration, func(linkhub.Ack, error)) error {
	return nil
}
func (pruneLink) EmitNodeStatus(context.Context, string, string, string, string) {}

type pruneRolloutStore struct {
	mu  sync.Mutex
	raw string
}

func (m *pruneRolloutStore) GetUpdateRollout(context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.raw, nil
}

func (m *pruneRolloutStore) SaveUpdateRollout(_ context.Context, v string) error {
	m.mu.Lock()
	m.raw = v
	m.mu.Unlock()
	return nil
}

// A canary flagged before its server was deleted (the live case: the old vps1) must be dropped at
// boot, or every release waits at the canary stage forever.
func TestPruneDeletedCanaries(t *testing.T) {
	a := newAcctHarness(t)
	ctx := context.Background()
	uid := a.uid(a.register("user@example.com"))
	n, err := a.st.CreateNode(ctx, contracts.Node{UserID: uid, Name: "vps new", Status: contracts.NodeStatusOffline})
	if err != nil {
		t.Fatal(err)
	}
	up := updates.New(updates.Config{Link: pruneLink{}, Store: a.st, Release: func() (updates.Release, error) {
		return updates.Release{}, updates.ErrNoRelease
	}})
	up.SetRolloutStore(&pruneRolloutStore{})
	gone := "ebf24510632eb49b45a811f9f9817d2d"
	flagged := []string{gone, n.ID}
	if err := up.ConfigureRolloutPolicy(updates.RolloutPolicy{SoakSeconds: 3600, CanaryNodes: &flagged}); err != nil {
		t.Fatal(err)
	}
	s := &server{deps: Deps{Store: a.st}, acct: a.st.(accountstore.Store), updates: up}

	if got := s.pruneDeletedCanaries(ctx); got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
	if c := up.Rollout().CanaryNodes; len(c) != 1 || c[0] != n.ID {
		t.Fatalf("canaries = %v, want [%s]", c, n.ID)
	}
	if got := s.pruneDeletedCanaries(ctx); got != 0 {
		t.Fatalf("second run dropped %d", got)
	}
}
