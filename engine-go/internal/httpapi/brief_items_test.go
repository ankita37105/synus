package httpapi

import (
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func briefTask(id, thread, title, status, errText string, finished time.Time) contracts.Task {
	return contracts.Task{ID: id, ThreadID: thread, Title: title, Status: status, Error: errText, FinishedAt: finished, StartedAt: finished}
}

func TestBriefTaskItems_ModelErrorsAreCalm(t *testing.T) {
	now := time.Now()
	since := now.Add(-24 * time.Hour)
	at := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	tasks := []contracts.Task{
		briefTask("1", "t1", "run agents", contracts.TaskFailed, "Concurrency limit exceeded for account, please retry later", at(50)),
		briefTask("2", "t2", "retry", contracts.TaskFailed, "DeepSeek V4.1 reasoning_effort must be low, high, xhigh, max, or an integer within [1, 100] in chat_template_kwargs", at(40)),
		briefTask("3", "t3", "okay can you please start working on offsite seo", contracts.TaskFailed, "HTTP 429: Request limit reached. Please upgrade your plan or wait for the daily limit to reset at 00:00 UTC.", at(30)),
		// same request failed again: listed once
		briefTask("4", "t3", "okay can you please start working on offsite seo", contracts.TaskFailed, "HTTP 503: service unavailable", at(20)),
		// bare retry in a chat that already has a failed request: folded in
		briefTask("5", "t3", "retry", contracts.TaskFailed, "HTTP 429: Request limit reached", at(10)),
		// failed, but a later turn of the chat finished: not listed
		briefTask("6", "t4", "write the report", contracts.TaskFailed, "the model is overloaded", at(90)),
		briefTask("7", "t4", "write the report", contracts.TaskDone, "", at(80)),
		// a real, user-fixable failure stays, once
		briefTask("8", "t5", "deploy site", contracts.TaskFailed, "permission denied writing /etc/hosts", at(70)),
		briefTask("9", "t5", "deploy site", contracts.TaskFailed, "permission denied writing /etc/hosts", at(60)),
		{ID: "10", ThreadID: "t6", Title: "send the invoice", Status: contracts.TaskWaiting, StartedAt: at(5)},
		// a hub-started recovery turn that failed: not listed
		{ID: "11", ThreadID: "t7", Title: "recovery", Prompt: "[Synus recovery] try again", Status: contracts.TaskFailed, Error: "HTTP 429", FinishedAt: at(3)},
	}
	happened, needs := briefTaskItems(tasks, "bot", since)
	if len(happened) != 1 {
		t.Fatalf("happened = %+v", happened)
	}
	kinds := map[string]int{}
	var md strings.Builder
	for _, it := range needs {
		kinds[it.Kind]++
		md.WriteString(it.Title + " " + it.Text + "\n")
		if it.Kind == "task_retry" && (strings.Contains(strings.ToLower(it.Text), "429") || strings.Contains(strings.ToLower(it.Text), "limit")) {
			t.Errorf("raw error leaked: %+v", it)
		}
	}
	if kinds["task_retry"] != 3 || kinds["task_failed"] != 1 || kinds["approval"] != 1 || len(needs) != 5 {
		t.Fatalf("needs kinds = %v\n%s", kinds, md.String())
	}
	out := md.String()
	for _, bad := range []string{"Concurrency", "DeepSeek", "reasoning_effort", "HTTP", "UTC", "429", "503"} {
		if strings.Contains(out, bad) {
			t.Errorf("brief leaks %q:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "“okay can you please start working on offsite seo” didn't finish") {
		t.Errorf("missing calm line:\n%s", out)
	}
	if !strings.Contains(out, "permission denied") {
		t.Errorf("real failure missing:\n%s", out)
	}
}

func TestBriefTaskItems_BareRetryAloneIsKept(t *testing.T) {
	now := time.Now()
	_, needs := briefTaskItems([]contracts.Task{
		briefTask("1", "t1", "retry", contracts.TaskFailed, "HTTP 429: Request limit reached", now.Add(-time.Hour)),
	}, "bot", now.Add(-24*time.Hour))
	if len(needs) != 1 || needs[0].Kind != "task_retry" {
		t.Fatalf("needs = %+v", needs)
	}
}

func TestBriefMarkdown_RetryLine(t *testing.T) {
	b := briefResult{Sections: briefSections{NeedsYou: []briefItem{
		{Kind: "task_retry", Title: "“do seo”", Text: briefRetryText},
		{Kind: "task_failed", Title: "deploy", Text: "permission denied"},
	}}}
	md := b.markdown()
	if !strings.Contains(md, "- “do seo” didn't finish — the model service was busy.") || !strings.Contains(md, "- deploy — permission denied") {
		t.Fatalf("markdown = %q", md)
	}
}
