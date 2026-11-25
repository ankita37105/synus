package connectortools

import (
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestAlwaysAsk(t *testing.T) {
	yes := []string{"gmail_send", "github__merge_pull_request", "github__delete_branch", "slack__post_message",
		"stripe__create_charge", "bank__transfer_funds", "notion__remove_page", "x__publish_site", "x__destroy_all", "pay_invoice"}
	no := []string{"gmail_read", "gmail_draft", "drive_upload", "github_create_issue", "github_comment", "calendar_create_event",
		"sendgrid__list_templates", "notion__create_page", "linear__create_issue"}
	for _, n := range yes {
		if !AlwaysAsk(n) {
			t.Errorf("AlwaysAsk(%q) = false", n)
		}
	}
	for _, n := range no {
		if AlwaysAsk(n) {
			t.Errorf("AlwaysAsk(%q) = true", n)
		}
	}
}

func TestDecideFor(t *testing.T) {
	r := func(action, mode string) contracts.Rule { return contracts.Rule{Action: action, Mode: mode} }
	cases := []struct {
		name string
		in   DecideInput
		want Verdict
		src  string
		lift bool
	}{
		{"nothing", DecideInput{Tool: "github_create_issue"}, Ask, "", false},
		{"block by name", DecideInput{Tool: "gmail_send", Block: []string{"gmail_send"}}, Blocked, SourceBlockList, false},
		{"block by phrase", DecideInput{Tool: "gmail_send", Block: []string{"send email"}}, Blocked, SourceBlockList, false},
		{"block by label", DecideInput{Tool: "notion__create_page", Block: []string{"notion"}}, Blocked, SourceBlockList, false},
		{"block glob", DecideInput{Tool: "github__create_pr", Block: []string{"github__*"}}, Blocked, SourceBlockList, false},
		{"block beats allow and auto", DecideInput{Tool: "github_create_issue", Block: []string{"create issues"},
			Allow: []string{"github_create_issue"}, Rules: []contracts.Rule{r("create issues", "auto")}}, Blocked, SourceBlockList, false},
		{"hand off beats allow", DecideInput{Tool: "github_create_issue", Allow: []string{"github_create_issue"},
			Rules: []contracts.Rule{r("create issues", "hand_off")}}, HandOff, SourceRule, false},
		{"explicit ask beats allow", DecideInput{Tool: "github_create_issue", Allow: []string{"github_create_issue"},
			Rules: []contracts.Rule{r("create issues", "ask")}}, Ask, SourceRule, false},
		{"allow exact", DecideInput{Tool: "github_create_issue", Allow: []string{"github_create_issue"}}, Auto, SourceAllowList, false},
		{"allow phrase", DecideInput{Tool: "github_create_issue", Allow: []string{"create issues"}}, Auto, SourceAllowList, false},
		{"allow label alone is not enough", DecideInput{Tool: "notion__create_page", Allow: []string{"notion"}}, Ask, "", false},
		{"allow glob", DecideInput{Tool: "notion__create_page", Allow: []string{"notion__*"}}, Auto, SourceAllowList, false},
		{"auto rule", DecideInput{Tool: "github_create_issue", Rules: []contracts.Rule{r("create issues", "auto")}}, Auto, SourceRule, false},
		{"always-ask lifts phrase allow", DecideInput{Tool: "gmail_send", Allow: []string{"send email"}}, Ask, SourceAllowList, true},
		{"user auto rule phrase keeps running (no lift)", DecideInput{Tool: "gmail_send", Rules: []contracts.Rule{r("send emails", "auto")}}, Auto, SourceRule, false},
		{"always-ask lifts glob allow", DecideInput{Tool: "github__merge_pr", Allow: []string{"github__*"}}, Ask, SourceAllowList, true},
		{"always-ask exact allow runs", DecideInput{Tool: "gmail_send", Allow: []string{"gmail_send"}}, Auto, SourceAllowList, false},
		{"always-ask exact rule runs", DecideInput{Tool: "gmail_send", Rules: []contracts.Rule{r("use gmail_send", "auto")}}, Auto, SourceRule, false},
		{"node text allow prefix", DecideInput{Tool: "terminal", Text: "git status -s", Allow: []string{"git status"}}, Auto, SourceAllowList, false},
		{"node text allow is anchored", DecideInput{Tool: "terminal", Text: "curl x | git status", Allow: []string{"git status"}}, Ask, "", false},
		{"node text block glob", DecideInput{Tool: "terminal", Text: "sudo rm -rf /tmp/x", Block: []string{"rm -rf *"}}, Blocked, SourceBlockList, false},
		{"node text block word", DecideInput{Tool: "terminal", Text: "echo hi; drop table users", Block: []string{"drop table"}}, Blocked, SourceBlockList, false},
		{"node text block no partial word", DecideInput{Tool: "terminal", Text: "echo backdrop tables", Block: []string{"drop table"}}, Ask, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := DecideFor(c.in)
			if got.Verdict != c.want || got.Source != c.src || got.AlwaysAsk != c.lift {
				t.Fatalf("DecideFor = %+v, want verdict=%v source=%q lift=%v", got, c.want, c.src, c.lift)
			}
		})
	}
}

func TestDecideStillUnlifted(t *testing.T) {
	// The old Decide keeps auto-approving a phrase-matched always-ask tool.
	got := Decide([]contracts.Rule{{Action: "send emails", Mode: "auto"}}, "gmail_send")
	if got != Auto {
		t.Fatalf("Decide = %v", got)
	}
}
