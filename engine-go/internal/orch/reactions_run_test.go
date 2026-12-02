package orch

import (
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestBuildRun_ReactionNoteOnReactedReplies(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	th, err := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, m := range []contracts.Message{
		{ID: "a1", ThreadID: th.ID, Role: "assistant", Content: "first answer"},
		{ID: "a2", ThreadID: th.ID, Role: "assistant", Content: "second answer"},
	} {
		m.CreatedAt = now.Add(time.Duration(i-5) * time.Minute)
		if err := e.st.SaveMessage(e.ctx, e.user, m); err != nil {
			t.Fatal(err)
		}
	}
	rs := e.st.(contracts.ReactionStore)
	if _, err := rs.SetReaction(e.ctx, e.user, "a1", "👍", true); err != nil {
		t.Fatal(err)
	}
	task := e.chatIn(th, n, "", "thanks, next?")

	run := e.build(task)
	var first, second, last string
	for _, m := range run.Messages {
		switch {
		case strings.HasPrefix(m.Content, "first answer"):
			first = m.Content
		case strings.HasPrefix(m.Content, "second answer"):
			second = m.Content
		}
		last = m.Content
	}
	if !strings.Contains(first, "[The user reacted 👍 to this reply]") {
		t.Fatalf("reacted reply has no note: %q", first)
	}
	if second != "second answer" || last != "thanks, next?" {
		t.Fatalf("unreacted reply / user message changed: %q / %q", second, last)
	}
	// run only: the stored message is untouched
	msgs, _ := e.st.ListMessages(e.ctx, e.user, th.ID)
	for _, m := range msgs {
		if m.ID == "a1" && m.Content != "first answer" {
			t.Fatalf("stored message was changed: %q", m.Content)
		}
	}
}
