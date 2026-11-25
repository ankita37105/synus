package contracts

import (
	"encoding/json"
	"testing"
)

func TestRoutineLineMetaIsNotABotLine(t *testing.T) {
	m := RoutineLineMeta(LineRoutineRan, map[string]any{"routine_id": "r"})
	if m["line"] != LineRoutineRan || m["type"] != LineRoutineRan {
		t.Fatalf("meta = %v", m)
	}
	b, _ := json.Marshal(m)
	if _, ok := ParseSystemLine(string(b)); ok {
		t.Fatal("a routine line must not parse as a bot line")
	}
	if _, ok := ParseSystemLine(`{"type":"routine_ran","routine_id":"r"}`); ok {
		t.Fatal("a legacy routine row must not parse as a bot line")
	}
	if l, ok := ParseSystemLine(SystemLine{Line: LineGuard, Bots: []string{"a"}}.Meta()); !ok || l.Line != LineGuard {
		t.Fatal("a bot line must still parse")
	}
}
