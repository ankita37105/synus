package httpapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/skills"
)

func writeSkillFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "writing", "cover-letter")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: cover-letter\ndescription: Write a tailored cover letter for a job application.\n---\n\n# Cover letter\n\nOpen with the role you want.\n"
	if err := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWithSkillTools(t *testing.T) {
	ix, err := skills.Load(writeSkillFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	base := func(context.Context, string) ([]connectortools.Tool, error) {
		return []connectortools.Tool{{Name: "gmail_send"}, {Name: "find_skills"}}, nil
	}
	list, err := withSkillTools(base, ix)(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range list {
		names = append(names, tl.Name)
		if tl.SideEffect {
			t.Errorf("%s must not need approval", tl.Name)
		}
	}
	if got := strings.Join(names, ","); got != "gmail_send,find_skills,load_skill,read_skill_file" {
		t.Errorf("tools = %s", got)
	}
	out, err := list[len(list)-3].Run(context.Background(), "u1", "t1", json.RawMessage(`{"query":"cover letter"}`))
	if err != nil || !strings.Contains(out, "cover-letter") {
		t.Errorf("find_skills run: %q %v", out, err)
	}
	// A failing connector source must not hide the skills.
	bad := func(context.Context, string) ([]connectortools.Tool, error) { return nil, context.DeadlineExceeded }
	if l, err := withSkillTools(bad, ix)(context.Background(), "u1"); err != nil || len(l) != 3 {
		t.Errorf("failing base: %d tools, %v", len(l), err)
	}
	// No skills: the base source is returned untouched.
	if withSkillTools(nil, nil) != nil {
		t.Error("empty index with no base should stay nil")
	}
}

// The cloud agent offers the skill tools to the model and can run them.
func TestCloudAgentHasSkillTools(t *testing.T) {
	t.Setenv("SYNUS_SKILLS_DIR", writeSkillFixture(t))
	sw := &swapLLM{}
	e := cloudE2E(t, &fakeKeys{model: "gpt-fake", client: sw}, 0)

	var mu sync.Mutex
	var offered []string
	var loaded string
	sw.set(&scriptLLM{script: func(n int, req llm.Request) (llm.Message, error) {
		mu.Lock()
		defer mu.Unlock()
		if n == 1 {
			for _, tl := range req.Tools {
				offered = append(offered, tl.Name)
			}
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "load_skill", Arguments: json.RawMessage(`{"name":"cover-letter"}`)}}}, nil
		}
		last := req.Messages[len(req.Messages)-1]
		loaded = last.Content
		return llm.Message{Role: "assistant", Content: "done"}, nil
	}})
	tok := e.user("skills@example.com")
	thread := e.newThread(tok, map[string]any{})
	task := e.say(tok, thread, map[string]any{"content": "write a cover letter", "node_id": "cloud"})
	e.waitTask(tok, task["id"].(string), "done", "failed")

	mu.Lock()
	defer mu.Unlock()
	got := strings.Join(offered, ",")
	for _, want := range []string{"web_search", "find_skills", "load_skill", "read_skill_file"} {
		if !strings.Contains(got, want) {
			t.Errorf("tools offered to the model = %s, lacks %s", got, want)
		}
	}
	if !strings.Contains(loaded, "Open with the role you want.") {
		t.Errorf("load_skill result = %q", loaded)
	}
}
