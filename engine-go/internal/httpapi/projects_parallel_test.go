package httpapi

import "testing"

// TestE2E_ProjectMaxParallel: projects expose max_parallel (default 4, 1..32);
// create and update accept it and reject anything outside the range.
func TestE2E_ProjectMaxParallel(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("mp@example.com")

	p := e.newProject(tok, map[string]any{"name": "Default"})
	if p["max_parallel"] != float64(4) {
		t.Fatalf("default max_parallel = %v", p["max_parallel"])
	}
	p8 := e.newProject(tok, map[string]any{"name": "Eight", "max_parallel": 8})
	if p8["max_parallel"] != float64(8) {
		t.Fatalf("created max_parallel = %v", p8["max_parallel"])
	}
	for _, bad := range []any{0, 33, -1, 2.5, "4", nil} {
		code, m := e.do("POST", "/api/projects", tok, map[string]any{"name": "Bad", "max_parallel": bad})
		e.expectStatus(400, "invalid_max_parallel", code, m, "create with bad max_parallel")
	}

	id := p["id"].(string)
	code, m := e.do("PUT", "/api/projects/"+id, tok, map[string]any{"max_parallel": 32})
	e.expectStatus(200, "", code, m, "update max_parallel")
	if got := m["project"].(map[string]any); got["max_parallel"] != float64(32) || got["name"] != "Default" {
		t.Fatalf("updated = %v", got)
	}
	code, m = e.do("PUT", "/api/projects/"+id, tok, map[string]any{"max_parallel": 33})
	e.expectStatus(400, "invalid_max_parallel", code, m, "update with 33")
	code, m = e.do("PUT", "/api/projects/"+id, tok, map[string]any{"name": "Renamed"})
	e.expectStatus(200, "", code, m, "rename keeps max_parallel")
	if got := m["project"].(map[string]any); got["max_parallel"] != float64(32) {
		t.Fatalf("after rename = %v", got)
	}

	_, m = e.do("GET", "/api/projects", tok, nil)
	seen := 0
	for _, raw := range m["projects"].([]any) {
		switch pr := raw.(map[string]any); pr["id"] {
		case id:
			seen++
			if pr["max_parallel"] != float64(32) {
				t.Fatalf("list max_parallel = %v", pr["max_parallel"])
			}
		case p8["id"]:
			seen++
			if pr["max_parallel"] != float64(8) {
				t.Fatalf("list max_parallel = %v", pr["max_parallel"])
			}
		}
	}
	if seen != 2 {
		t.Fatalf("list = %v", m)
	}
}
