package cloudagent

import (
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/llm"
)

func TestDeepModeShapesTheRun(t *testing.T) {
	for _, tc := range []struct {
		mode     string
		wantDeep bool
	}{{"fast", false}, {"deep", true}} {
		h := newHarness(t, nil)
		tk := h.task("research this")
		tk.Mode = tc.mode
		fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
			return llm.Message{Role: "assistant", Content: "ok", StopReason: llm.StopEnd}, nil
		}}
		if err := h.start(tk, fake); err != nil {
			t.Fatal(err)
		}
		h.waitStatus(tk.ID, contracts.TaskDone)
		h.agent.Wait()
		reqs := fake.requests()
		if len(reqs) == 0 {
			t.Fatal("no model call")
		}
		sys := reqs[0].Messages[0].Content
		if got := strings.Contains(sys, "Deep mode"); got != tc.wantDeep {
			t.Errorf("%s: deep hint in prompt = %v", tc.mode, got)
		}
		if got := reqs[0].ReasoningEffort == "high"; got != tc.wantDeep {
			t.Errorf("%s: effort = %q", tc.mode, reqs[0].ReasoningEffort)
		}
	}
}

func TestModeSteps(t *testing.T) {
	if modeSteps("deep") <= modeSteps("fast") || modeSteps("fast") != MaxSteps {
		t.Fatal("deep must allow more steps than fast")
	}
}
