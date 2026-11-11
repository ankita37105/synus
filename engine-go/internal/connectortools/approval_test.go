package connectortools

import (
	"testing"

	"github.com/synus/hub/internal/contracts"
)

func TestDecide(t *testing.T) {
	r := func(action, mode string) contracts.Rule { return contracts.Rule{Action: action, Mode: mode} }
	cases := []struct {
		name  string
		rules []contracts.Rule
		tool  string
		want  Verdict
	}{
		{"no rules", nil, "gmail_send", Ask},
		{"auto phrase", []contracts.Rule{r("Send emails", "auto")}, "gmail_send", Auto},
		{"auto exact name", []contracts.Rule{r("use gmail_send freely", "auto")}, "gmail_send", Auto},
		{"other tool not covered", []contracts.Rule{r("Send emails", "auto")}, "drive_upload", Ask},
		{"read phrase does not cover send", []contracts.Rule{r("read emails", "auto")}, "gmail_send", Ask},
		{"when_told is ask", []contracts.Rule{r("send emails", "when_told")}, "gmail_send", Ask},
		{"hand off", []contracts.Rule{r("Send emails", "hand_off")}, "gmail_send", HandOff},
		{"hand off beats auto", []contracts.Rule{r("send emails", "auto"), r("gmail_send", "hand_off")}, "gmail_send", HandOff},
		{"ask beats earlier auto", []contracts.Rule{r("send emails", "auto"), r("send emails", "ask")}, "gmail_send", Ask},
		{"substring is not a match", []contracts.Rule{r("resend emailsx", "auto")}, "gmail_send", Ask},
		{"mcp label alone never auto", []contracts.Rule{r("Anything in Notion", "auto")}, "notion__create_page", Ask},
		{"mcp label + tool name auto", []contracts.Rule{r("create page in Notion", "auto")}, "notion__create_page", Auto},
		{"mcp explicit all tools auto", []contracts.Rule{r("all Notion tools", "auto")}, "notion__delete_page", Auto},
		{"mcp label hand off", []contracts.Rule{r("Notion", "hand_off")}, "notion__create_page", HandOff},
		{"mcp label ask", []contracts.Rule{r("Notion", "ask"), r("create page in Notion", "auto")}, "notion__create_page", Ask},
		{"ask does not hide later hand off", []contracts.Rule{r("send emails", "ask"), r("send emails", "hand_off")}, "gmail_send", HandOff},
		{"mcp label other", []contracts.Rule{r("Anything in Notion", "auto")}, "linear__create_issue", Ask},
		{"github issue", []contracts.Rule{r("create issues", "auto")}, "github_create_issue", Auto},
		{"github comment not issue", []contracts.Rule{r("create issues", "auto")}, "github_comment", Ask},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Decide(c.rules, c.tool); got != c.want {
				t.Fatalf("Decide = %v, want %v", got, c.want)
			}
		})
	}
}
