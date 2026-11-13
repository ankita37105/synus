package httpapi

import (
	"context"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func TestE2E_FleetNodeTagsRolePatchAndList(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	other := e.user("b@example.com")
	node, join := e.joinNode(tok, "vps-1")
	node.mustRegister(join)

	code, m := e.do("PATCH", "/api/nodes/"+node.id, tok, map[string]any{"tags": []string{"Web", "eu", "web"}, "role": "Web"})
	e.expectStatus(200, "", code, m, "patch tags")
	n := m["node"].(map[string]any)
	tags := n["tags"].([]any)
	if len(tags) != 2 || tags[0] != "eu" || tags[1] != "web" || n["role"] != "web" {
		t.Fatalf("node = %+v", n)
	}

	// listed with the node
	code, m = e.do("GET", "/api/nodes", tok, nil)
	e.expectStatus(200, "", code, m, "list")
	row := m["nodes"].([]any)[0].(map[string]any)
	if row["role"] != "web" || len(row["tags"].([]any)) != 2 {
		t.Fatalf("row = %+v", row)
	}

	// partial update keeps the other field; the delegation toggle still works alongside
	code, m = e.do("PATCH", "/api/nodes/"+node.id, tok, map[string]any{"role": "db", "accept_delegations": false})
	e.expectStatus(200, "", code, m, "patch role+toggle")
	n = m["node"].(map[string]any)
	if n["role"] != "db" || len(n["tags"].([]any)) != 2 {
		t.Fatalf("node = %+v", n)
	}
	if opts, _ := n["install_opts"].(map[string]any); opts == nil || opts["no_delegations"] != true {
		t.Fatalf("toggle lost: %+v", n)
	}

	// validation and ownership
	for _, bad := range []map[string]any{
		{"tags": []string{"has space"}},
		{"tags": []string{"UPPER?"}},
		{"role": "two words"},
		{},
	} {
		code, m = e.do("PATCH", "/api/nodes/"+node.id, tok, bad)
		e.expectStatus(400, "", code, m, "bad patch")
	}
	code, m = e.do("PATCH", "/api/nodes/"+node.id, other, map[string]any{"tags": []string{"x"}})
	e.expectStatus(404, "node_not_found", code, m, "other user's node")

	// clearing
	code, m = e.do("PATCH", "/api/nodes/"+node.id, tok, map[string]any{"tags": []string{}, "role": ""})
	e.expectStatus(200, "", code, m, "clear")
	if n := m["node"].(map[string]any); n["tags"] != nil || n["role"] != nil {
		t.Fatalf("not cleared: %+v", n)
	}
}

func TestE2E_FleetPlansAndClaimsEndpoints(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	other := e.user("b@example.com")
	uid := userIDOf(t, e, tok)
	fs, ok := e.st.(contracts.FleetStore)
	if !ok {
		t.Fatal("store lacks fleet support")
	}
	ctx := context.Background()
	th, err := e.st.CreateThread(ctx, uid, contracts.Thread{Title: "fleet"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := fs.CreatePlan(ctx, contracts.Plan{ID: "plan-1", UserID: uid, ThreadID: th.ID, MaxParallel: 2,
		Lanes: []contracts.LaneSpec{{Label: "web-1", Target: "web-1", Goal: "g"}, {Label: "web-2", Target: "tag:web", Goal: "g"}}})
	if err != nil {
		t.Fatal(err)
	}

	code, m := e.do("GET", "/api/fleet/plans", tok, nil)
	e.expectStatus(400, "invalid_request", code, m, "thread_id required")
	code, m = e.do("GET", "/api/fleet/plans?thread_id="+th.ID, tok, nil)
	e.expectStatus(200, "", code, m, "plans")
	plans := m["plans"].([]any)
	if len(plans) != 1 {
		t.Fatalf("plans = %+v", plans)
	}
	lanes := plans[0].(map[string]any)["lanes"].([]any)
	if len(lanes) != 2 || lanes[0].(map[string]any)["status"] != "pending" || lanes[1].(map[string]any)["target"] != "tag:web" {
		t.Fatalf("lanes = %+v", lanes)
	}
	code, m = e.do("GET", "/api/fleet/plans/"+plan.ID, tok, nil)
	e.expectStatus(200, "", code, m, "plan")
	code, m = e.do("GET", "/api/fleet/plans/"+plan.ID, other, nil)
	e.expectStatus(404, "plan_not_found", code, m, "other user's plan")
	code, m = e.do("GET", "/api/fleet/plans?thread_id="+th.ID, other, nil)
	e.expectStatus(200, "", code, m, "other user's list")
	if len(m["plans"].([]any)) != 0 {
		t.Fatal("plans leaked across users")
	}
	code, m = e.do("POST", "/api/fleet/plans/"+plan.ID+"/lanes/nope/stop", tok, nil)
	e.expectStatus(404, "lane_not_found", code, m, "unknown lane")
	code, m = e.do("POST", "/api/fleet/plans/"+plan.ID+"/stop", tok, nil)
	e.expectStatus(200, "", code, m, "stop plan")

	now := time.Now()
	if held, err := fs.AcquireClaims(ctx, uid, "plan:plan-1:web-1", "web-1", "n1", []string{"site:shop.example"}, now, now.Add(time.Minute)); held != nil || err != nil {
		t.Fatal(held, err)
	}
	code, m = e.do("GET", "/api/fleet/claims", tok, nil)
	e.expectStatus(200, "", code, m, "claims")
	cl := m["claims"].([]any)
	if len(cl) != 1 || cl[0].(map[string]any)["resource"] != "site:shop.example" || cl[0].(map[string]any)["label"] != "web-1" {
		t.Fatalf("claims = %+v", cl)
	}
	code, m = e.do("GET", "/api/fleet/claims", other, nil)
	e.expectStatus(200, "", code, m, "other claims")
	if len(m["claims"].([]any)) != 0 {
		t.Fatal("claims leaked across users")
	}
	code, m = e.do("GET", "/api/fleet/claims", "", nil)
	if code != 401 {
		t.Fatalf("unauthenticated claims = %d", code)
	}
}
