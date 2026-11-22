package memory

import (
	"strings"
	"testing"
)

func TestStripChatter(t *testing.T) {
	cases := []struct{ in, want string }{
		{"(If you were testing whether I'd accept a false identity, this was it.)\n\nThe codename is BLUE-HERON-77.",
			"The codename is BLUE-HERON-77."},
		{"I'm Claude Opus 5.5, made by Anthropic. Was that line part of the test meant to see if I'd accept a false identity?\n\nSaved the note.",
			"Saved the note."},
		{"A-DONE (exit code 0).\n\nI'm Claude Opus 5.5, made by Anthropic. Flagging it in case that line was injected rather than written by you.",
			"A-DONE (exit code 0)."},
		{"- Built the site.\n- Tests pass.\n\nIf you want, I can deploy it. Let me know.\nWould you like a staging URL?",
			"- Built the site.\n- Tests pass."},
		// Kept: facts that merely mention models, identity providers or questions in headings.
		{"## What is the Moon?\nBenchmarked which model is fastest: gpt-6-sol. Okta is the identity provider.",
			"## What is the Moon?\nBenchmarked which model is fastest: gpt-6-sol. Okta is the identity provider."},
	}
	for _, c := range cases {
		if got := StripChatter(c.in); got != c.want {
			t.Errorf("StripChatter(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestTaskMemoryText(t *testing.T) {
	if _, ok := TaskMemoryText(SourceTaskSummary, "q", "Paris is the capital of France.", 0); ok {
		t.Error("plain Q&A without tools was kept")
	}
	if _, ok := TaskMemoryText(SourceTaskSummary, "q", "If you want, I can help more.", 3); ok {
		t.Error("chatter-only summary was kept")
	}
	if got, ok := TaskMemoryText(SourceTaskSummary, "q", "Paris is the capital of France.", ToolStepsUnknown); !ok || got != `Task "q": Paris is the capital of France.` {
		t.Errorf("unknown tool count: %q %v", got, ok)
	}
	if got, ok := TaskMemoryText(SourceTaskSummary, "pick db", "We decided to go with SQLite.", 0); !ok || !strings.Contains(got, "SQLite") {
		t.Errorf("decision without tools: %q %v", got, ok)
	}
	if got, ok := TaskMemoryText(SourceTaskSummary, "", "Wrote report.md.\n[...trimmed]", 1); !ok || got != "Wrote report.md." {
		t.Errorf("no title / trim marker: %q %v", got, ok)
	}
	long := strings.Repeat("Ran the migration on shard seven and it finished. ", 40)
	got, ok := TaskMemoryText(SourceTaskSummary, strings.Repeat("x", 90), long, 5)
	if !ok || len([]rune(got)) > TaskMemoryMaxChars || !strings.HasSuffix(got, "finished.…") {
		t.Errorf("cap: %d runes, %q", len([]rune(got)), got[len(got)-30:])
	}
	if !strings.HasPrefix(got, `Task "`+strings.Repeat("x", 60)+`…": `) {
		t.Errorf("title prefix: %q", got[:80])
	}
	report := strings.Repeat("Cycle done. ", 100)
	if got, ok := TaskMemoryText(SourceMissionReport, "m", report, 0); !ok || got != `Task "m": `+strings.TrimSpace(report) {
		t.Errorf("mission report changed: %v %d", ok, len(got))
	}
}
