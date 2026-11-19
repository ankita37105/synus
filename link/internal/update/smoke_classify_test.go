package update

import (
	"context"
	"testing"
	"time"
)

// Admission answers that are about keys or the model are skipped; other 4xx fail.
func TestAgentSmokeAdmissionClassification(t *testing.T) {
	cases := map[string]struct {
		agent  *fakeAgent
		status string
	}{
		"401 key race is skipped":         {&fakeAgent{startStatus: 401, startMsg: "bad key"}, SmokeSkipped},
		"403 is skipped":                  {&fakeAgent{startStatus: 403, startMsg: "forbidden"}, SmokeSkipped},
		"409 busy is skipped":             {&fakeAgent{startStatus: 409, startMsg: "busy"}, SmokeSkipped},
		"503 busy is skipped":             {&fakeAgent{startStatus: 503, startMsg: "draining"}, SmokeSkipped},
		"405 old agent is skipped":        {&fakeAgent{startStatus: 405, startMsg: "method"}, SmokeSkipped},
		"400 model message is skipped":    {&fakeAgent{startStatus: 400, startMsg: "No model configured for this profile"}, SmokeSkipped},
		"400 other fails":                 {&fakeAgent{startStatus: 400, startMsg: "unexpected field 'input'"}, SmokeFailed},
		"422 fails":                       {&fakeAgent{startStatus: 422, startMsg: "schema"}, SmokeFailed},
		"model ok readiness still runs":   {&fakeAgent{modelStatus: "ok", events: []map[string]any{ev("run.completed")}}, SmokePassed},
		"other readiness value still run": {&fakeAgent{modelStatus: "unknown", events: []map[string]any{ev("run.completed")}}, SmokePassed},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := AgentSmoke(context.Background(), c.agent.server(t), time.Second)
			if r.Status != c.status {
				t.Fatalf("status %q (%s: %v), want %q", r.Status, r.Reason, r.Cause, c.status)
			}
		})
	}
}

// Code errors win over model words in the same message: a broken provider import is a
// broken bundle, not a missing key.
func TestClassifyRunErrorPrecedence(t *testing.T) {
	cases := map[string]string{
		"ImportError: cannot import name 'X' from 'provider.openai'":     SmokeFailed,
		"AttributeError: 'NoneType' object has no attribute 'api_key'":   SmokeFailed,
		"TypeError: create() got an unexpected keyword argument 'tools'": SmokeFailed,
		"Error code: 401 - invalid api key":                              SmokeSkipped,
		"insufficient credits on your account":                           SmokeSkipped,
		"upstream connection reset":                                      SmokeSkipped,
		"":                                                               SmokeFailed,
	}
	for msg, want := range cases {
		if got := classifyRunError(msg); got.Status != want {
			t.Errorf("%q: %s, want %s", msg, got.Status, want)
		}
		if got := classifyRunError(msg); got.Reason == "" || got.Cause == nil {
			t.Errorf("%q: reason/cause missing: %+v", msg, got)
		}
	}
}

func TestAgentSmokeNilClientSkipped(t *testing.T) {
	if r := AgentSmoke(context.Background(), nil, time.Second); r.Status != SmokeSkipped {
		t.Fatalf("nil client: %+v", r)
	}
}
