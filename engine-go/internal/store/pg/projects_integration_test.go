package pg

import (
	"testing"

	"github.com/synus/hub/internal/store/storetest"
)

// TestPG_ProjectsSuite runs the shared v2.1 conformance suite on Postgres
// (skipped unless SYNUS_TEST_DATABASE_URL is set; uses a throwaway schema).
func TestPG_ProjectsSuite(t *testing.T) {
	storetest.RunProjects(t, newTestStore(t))
}

func TestFtsOr(t *testing.T) {
	for in, want := range map[string]string{
		"":                        "",
		"  ":                      "",
		"nginx":                   "nginx",
		"Fix the NGINX config":    "fix or the or nginx or config",
		`"(nginx OR -staging & !`: "nginx or staging",
		"or OR Or":                "",
		"dup dup DUP":             "dup",
		"naïve café_1":            "naïve or café_1",
	} {
		if got := ftsOr(in); got != want {
			t.Errorf("ftsOr(%q) = %q, want %q", in, got, want)
		}
	}
}
