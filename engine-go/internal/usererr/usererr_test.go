package usererr

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSafe(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		auto     bool
		want     string
	}{
		{"429 auto", "HTTP 429: rate limit exceeded", true, ModelBusyAuto},
		{"quota pinned", "You exceeded your current quota", false, ModelBusy},
		{"concurrency", "concurrency limit reached", true, ModelBusyAuto},
		{"reasoning param", "unsupported parameter: reasoning_effort", false, ModelBusy},
		{"empty reply", "model returned an empty response", true, ModelBusyAuto},
		{"tool failure kept", "command timed out after 60s", true, "command timed out after 60s"},
		{"no connection kept", "the Gmail connection expired", false, "the Gmail connection expired"},
		{"user stop kept", "stopped by the user", true, "stopped by the user"},
		{"recovery wording kept", "Switched model after a rate limit", true, "Switched model after a rate limit"},
		{"empty", "", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Safe(tc.in, tc.auto); got != tc.want {
				t.Fatalf("Safe(%q)=%q want %q", tc.in, got, tc.want)
			}
		})
	}
	if got := SafeNeutral("HTTP 503 bad gateway"); got != ModelBusyNeutral {
		t.Fatalf("got %q", got)
	}
}

func TestScrubAgentFields(t *testing.T) {
	for name, in := range map[string]string{
		"top":     `{"id":"a1","error":"HTTP 429: rate limit"}`,
		"agent":   `{"agent":{"id":"a1","error":"HTTP 429: rate limit"}}`,
		"patch":   `{"agent_id":"a1","patch":{"error":"HTTP 429: rate limit"}}`,
		"quota":   `{"error":"quota exceeded"}`,
		"nonstr":  `{"error":null}`,
		"toolerr": `{"error":"command timed out"}`,
	} {
		t.Run(name, func(t *testing.T) {
			var m map[string]json.RawMessage
			if err := json.Unmarshal([]byte(in), &m); err != nil {
				t.Fatal(err)
			}
			ScrubAgentFields(m)
			b, _ := json.Marshal(m)
			got := string(b)
			switch name {
			case "nonstr", "toolerr":
				if strings.Contains(got, "calm") || strings.Contains(got, "model service") {
					t.Fatalf("rewrote a non-model error: %s", got)
				}
			default:
				if strings.Contains(got, "429") || strings.Contains(got, "quota") || !strings.Contains(got, "model service") {
					t.Fatalf("raw error leaked: %s", got)
				}
			}
		})
	}
}
