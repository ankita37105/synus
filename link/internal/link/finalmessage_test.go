package link

import "testing"

// Live 2026-11-22 (claude-opus-5.5 via a custom gateway): the model's final turn was the terminal
// tool-result JSON, once or several concatenated. The chat must show prose or a plain summary.
func TestFinalMessageEchoedToolJSON(t *testing.T) {
	const one = `{"output": "BYPASS-OK 999", "exit_code": 0, "error": null, "approval": "Command was flagged (script execution via -e/-c flag) and auto-approved by smart approval."}`
	cases := []struct {
		name, output string
		commands     int
		want         string
	}{
		{"single echo", one, 1, "Ran 1 command."},
		{"concatenated echoes", "\n\n" + one + `{"output": "total 8\ndrwx", "exit_code": 0, "error": null}` + one, 3, "Ran 3 commands."},
		{"echo then prose", one + "\n\nThe command printed BYPASS-OK 999.", 1, "The command printed BYPASS-OK 999."},
		{"normal prose", "Output: BYPASS-2 999\n\nYes. It was flagged and auto-approved by smart approval.", 1,
			"Output: BYPASS-2 999\n\nYes. It was flagged and auto-approved by smart approval."},
		{"quoted in a fence stays", "Here is the raw result:\n```json\n" + one + "\n```", 1,
			"Here is the raw result:\n```json\n" + one + "\n```"},
		{"other json stays", `Config: {"output": "a.txt", "mode": "fast"}`, 0, `Config: {"output": "a.txt", "mode": "fast"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, cs, ts, _ := newAgentsHandler(t)
			for i := 0; i < c.commands; i++ {
				h.mapEvent(ts, sev(2*i, "tool.started", "tool", "terminal", "tool_call_id", "c"+string(rune('a'+i))))
				h.mapEvent(ts, sev(2*i+1, "tool.completed", "tool", "terminal", "tool_call_id", "c"+string(rune('a'+i))))
			}
			h.mapEvent(ts, sev(50, "message.delta", "delta", c.output))
			if !h.mapEvent(ts, sev(51, "run.completed", "output", c.output)) {
				t.Fatal("run.completed did not end the run")
			}
			msgs := agentEvents(cs, KindMessage)
			if len(msgs) != 1 {
				t.Fatalf("got %d message events, want 1", len(msgs))
			}
			if got := payload(msgs[0])["content"]; got != c.want {
				t.Fatalf("content = %q, want %q", got, c.want)
			}
			sums := agentEvents(cs, KindTaskSummary)
			if len(sums) != 1 || payload(sums[0])["summary"] != c.want {
				t.Fatalf("summary = %v, want %q", sums, c.want)
			}
		})
	}
}

// The mission case: no tools ran this cycle and the model re-echoed earlier tool results.
func TestFinalMessageEchoNoSteps(t *testing.T) {
	if got, _ := finalReplyText(`{"output": "x", "exit_code": 0, "error": null}`, "", 0, 0); got != "Done." {
		t.Fatalf("got %q", got)
	}
	if got, _ := finalReplyText(`{"output": "x", "exit_code": 0, "error": null}`, "", 2, 1); got != "Finished 2 steps." {
		t.Fatalf("got %q", got)
	}
}
