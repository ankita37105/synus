package orch

import (
	"context"
	"strings"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Mission cycle handoff: every hub-scheduled cycle runs in a fresh agent
// session (RunMission.FreshSession), so the run instructions must carry what
// the previous cycles left behind. The goal, last report and tracker are
// already there; this adds a compact summary of the team notes board.

const (
	missionNotesFetch   = 40  // newest notes read from the board
	missionNoteMaxChars = 400 // one note in the summary
)

// missionNotesSummary is the newest notes of the mission's board (board id =
// thread id), oldest first, one line each, at most wire.MaxMissionNotesChars.
// "" when the store has no notes support or the board is empty.
func (o *Orch) missionNotesSummary(ctx context.Context, userID, threadID string) string {
	ms, ok := o.st.(contracts.MemoryStore)
	if !ok || threadID == "" {
		return ""
	}
	ns, err := ms.ListNotes(ctx, userID, threadID, missionNotesFetch)
	if err != nil || len(ns) == 0 {
		return ""
	}
	return notesSummary(ns, wire.MaxMissionNotesChars)
}

// notesSummary keeps the newest notes that fit in max characters (ns is oldest first).
func notesSummary(ns []contracts.Note, max int) string {
	var lines []string
	total := 0
	for i := len(ns) - 1; i >= 0; i-- {
		text := strings.Join(strings.Fields(ns[i].Text), " ")
		if text == "" {
			continue
		}
		line := "- " + clip(text, missionNoteMaxChars)
		if a := clip(strings.Join(strings.Fields(ns[i].Author), " "), 60); a != "" {
			line = "- (" + a + ") " + clip(text, missionNoteMaxChars)
		}
		n := len([]rune(line)) + 1
		if total+n > max {
			break
		}
		total += n
		lines = append(lines, line)
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}
