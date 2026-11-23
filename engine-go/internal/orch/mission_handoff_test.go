package orch

import (
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// A hub-scheduled cycle asks the node for a fresh agent session and carries the
// team notes board; a user-message mission turn continues the latest session.
func TestMissionRunFor_FreshSessionAndNotes(t *testing.T) {
	e := newEnv(t)
	missionClock(t, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	n := e.node("a", nodeOpt{})
	th := e.missionThread(n)
	ms, ok := e.st.(contracts.MemoryStore)
	if !ok {
		t.Skip("store has no notes")
	}
	for _, txt := range []string{"found the login page", "posted 3 articles"} {
		if _, err := ms.AddNote(e.ctx, contracts.Note{UserID: e.user, BoardID: th.ID, Author: "srv · main", Text: txt}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.o.StartMission(e.ctx, e.user, th.ID, "", "Grow traffic"); err != nil {
		t.Fatal(err)
	}
	cyc := e.cycleTasks(th.ID)[0]
	rm, _, ok := e.o.MissionRunFor(e.ctx, cyc)
	if !ok || !rm.FreshSession {
		t.Fatalf("scheduled cycle: %+v %v", rm, ok)
	}
	if !strings.Contains(rm.Notes, "found the login page") || !strings.Contains(rm.Notes, "posted 3 articles") ||
		strings.Index(rm.Notes, "found") > strings.Index(rm.Notes, "posted") {
		t.Fatalf("notes summary: %q", rm.Notes)
	}

	turn := e.chatTurn(th, n, "also post on reddit")
	rm, _, ok = e.o.MissionRunFor(e.ctx, turn)
	if !ok || rm.FreshSession {
		t.Fatalf("user mission turn must continue the session: %+v %v", rm, ok)
	}
}

func TestNotesSummary_KeepsNewestWithinCap(t *testing.T) {
	var ns []contracts.Note
	for i := 0; i < 40; i++ {
		ns = append(ns, contracts.Note{Author: "a", Text: strings.Repeat("x", 300) + string(rune('A'+i%26))})
	}
	ns[39].Text = "NEWEST"
	s := notesSummary(ns, wire.MaxMissionNotesChars)
	if len([]rune(s)) > wire.MaxMissionNotesChars {
		t.Fatalf("summary over cap: %d", len([]rune(s)))
	}
	if !strings.HasSuffix(s, "NEWEST") {
		t.Fatalf("newest note not last: %q", s[len(s)-40:])
	}
	if notesSummary(nil, 100) != "" {
		t.Fatal("empty board gives text")
	}
}
