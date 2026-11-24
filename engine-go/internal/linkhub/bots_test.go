package linkhub

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// botMsgStore records saved messages, created tasks and thread previews.
type botMsgStore struct {
	contracts.Store
	mu       sync.Mutex
	saved    []contracts.Message
	created  []contracts.Task
	previews map[string]string
}

func (s *botMsgStore) SaveMessage(ctx context.Context, userID string, m contracts.Message) error {
	s.mu.Lock()
	s.saved = append(s.saved, m)
	s.mu.Unlock()
	return s.Store.SaveMessage(ctx, userID, m)
}

func (s *botMsgStore) CreateTask(ctx context.Context, t contracts.Task) (contracts.Task, error) {
	s.mu.Lock()
	s.created = append(s.created, t)
	s.mu.Unlock()
	return s.Store.CreateTask(ctx, t)
}

func (s *botMsgStore) SetThreadPreview(_ context.Context, _, threadID, preview string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.previews[threadID] = preview
	return nil
}

func TestAssistantMessageAuthorAndPreview(t *testing.T) {
	bs := &botMsgStore{Store: newStore(t), previews: map[string]string{}}
	f := newFixture(t, bs)
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	task, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	task.BotID = "ada"
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	payload, _ := json.Marshal(map[string]string{"id": "m-real", "content": "Done.\nThe report   is ready"})
	f.hub.storeMessage(ctx, c, task, payload)
	if len(bs.saved) != 1 || bs.saved[0].AuthorKind != contracts.AuthorBot || bs.saved[0].AuthorBotID != "ada" {
		t.Fatalf("saved = %+v", bs.saved)
	}
	if got := bs.previews[th.ID]; got != "Done. The report is ready" {
		t.Fatalf("preview = %q", got)
	}
}

func TestScheduledRunIsRoutine(t *testing.T) {
	bs := &botMsgStore{Store: newStore(t), previews: map[string]string{}}
	f := newFixture(t, bs)
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	if _, err := f.hub.scheduleRunTask(context.Background(), c, wire.ScheduleRunData{RequestID: "r1", ScheduleID: "s1", Name: "daily"}); err != nil {
		t.Fatal(err)
	}
	if len(bs.created) != 1 || bs.created[0].Origin != contracts.OriginRoutine {
		t.Fatalf("created = %+v", bs.created)
	}
}
