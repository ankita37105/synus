package cloudagent

import (
	"strings"
	"testing"
)

func TestSkillsSection(t *testing.T) {
	s := skillsSection("- frontend-design: Visual design\n- landing-page-copy: Copy\n")
	for _, want := range []string{"- frontend-design: Visual design", "- landing-page-copy: Copy", "load_skill", "BEFORE", "find_skills"} {
		if !strings.Contains(s, want) {
			t.Errorf("section missing %q:\n%s", want, s)
		}
	}
	e := skillsSection("  ")
	if !strings.Contains(e, "find_skills") || strings.Contains(e, "relevant to this request") {
		t.Errorf("empty hints section = %q", e)
	}
	if !strings.Contains(htmlGuidance, "self-contained") || !strings.Contains(htmlGuidance, "previewed") {
		t.Error("html guidance incomplete")
	}
}
