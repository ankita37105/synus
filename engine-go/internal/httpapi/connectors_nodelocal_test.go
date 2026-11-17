package httpapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/wire"
)

const nodeLocalCatalog = `{"version":"t1","connectors":[
 {"id":"n8n-mcp-local","name":"n8n-mcp","category":"Automation","kind":"node_local","package":"n8n-mcp","command":"npx -y n8n-mcp","env":["N8N_API_URL","N8N_API_KEY"]}]}`

func nodeLocalE2E(t *testing.T) *e2e {
	return newE2E(t, e2eOpts{tweak: func(d *Deps) {
		path := filepath.Join(t.TempDir(), "catalog.json")
		if err := os.WriteFile(path, []byte(nodeLocalCatalog), 0o600); err != nil {
			t.Fatal(err)
		}
		m, err := connectors.New(d.Store.(connectors.Store), []byte("0123456789abcdef0123456789abcdef"),
			connectors.Config{PublicURL: testPublicURL, CatalogPath: path})
		if err != nil {
			t.Fatal(err)
		}
		d.ConnectorManager = m
	}})
}

func TestE2E_NodeLocalConnector_ConnectAndDisconnect(t *testing.T) {
	e := nodeLocalE2E(t)
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	url := "/api/connectors/catalog/n8n-mcp-local/connect"

	// a server is required; unknown env names are refused
	code, m := e.do("POST", url, tok, map[string]any{})
	e.expectStatus(400, "node_required", code, m, "no node")
	code, m = e.do("POST", url, tok, map[string]any{"node_id": node.id, "env": map[string]string{"EVIL": "x"}})
	e.expectStatus(400, "invalid_request", code, m, "bad env")
	code, m = e.do("POST", url, tok, map[string]any{"node_id": "nope"})
	e.expectStatus(404, "node_not_found", code, m, "unknown node")

	// connect: the node receives the command, args and env
	got := ackWith(node, wire.FrameAgentAPI, map[string]any{"status": 200, "body": map[string]any{"reloaded": true}})
	body := map[string]any{"node_id": node.id, "env": map[string]string{"N8N_API_KEY": "s3cr3t-key", "N8N_API_URL": "https://n8n.example.com"}}
	code, m = e.do("POST", url, tok, body)
	e.expectStatus(201, "", code, m, "connect")
	req := decodeData[wire.AgentAPIData](t, <-got)
	if req.Method != "PUT" || req.Path != "/synus/mcp/synus-n8n-mcp-local" {
		t.Fatalf("frame = %+v", req)
	}
	var push struct {
		Command string
		Args    []string
		Env     map[string]string
	}
	_ = json.Unmarshal(req.Body, &push)
	if push.Command != "npx" || strings.Join(push.Args, " ") != "-y n8n-mcp" || push.Env["N8N_API_KEY"] != "s3cr3t-key" {
		t.Fatalf("push = %+v", push)
	}
	if m["type"] != "node_mcp" || m["node_id"] != node.id || m["catalog_id"] != "n8n-mcp-local" {
		t.Fatalf("connector = %v", m)
	}
	if b, _ := json.Marshal(m); strings.Contains(string(b), "s3cr3t-key") {
		t.Fatalf("response leaks the secret: %s", b)
	}
	id := m["id"].(string)

	// the same entry cannot be connected twice to the same server
	code, m = e.do("POST", url, tok, body)
	e.expectStatus(409, "already_connected", code, m, "duplicate")

	// disconnect pushes a delete first
	got = ackWith(node, wire.FrameAgentAPI, map[string]any{"status": 200, "body": map[string]any{"removed": true}})
	code, _ = e.doRaw("DELETE", "/api/connectors/"+id, tok, nil, nil)
	if code != 204 {
		t.Fatalf("delete = %d", code)
	}
	if r := decodeData[wire.AgentAPIData](t, <-got); r.Method != "DELETE" || r.Path != "/synus/mcp/synus-n8n-mcp-local" {
		t.Fatalf("delete frame = %+v", r)
	}
	code, m = e.do("GET", "/api/connectors", tok, nil)
	e.expectStatus(200, "", code, m, "list")
	if l, _ := m["connectors"].([]any); len(l) != 0 {
		t.Fatalf("connectors left: %v", l)
	}
}

func TestE2E_NodeLocalConnector_Errors(t *testing.T) {
	e := nodeLocalE2E(t)
	tok := e.user("a@example.com")
	url := "/api/connectors/catalog/n8n-mcp-local/connect"

	// link without the capability: too old, and nothing is kept
	old := adminNodeUp(t, e, tok, "old", []string{wire.CapSteer})
	code, m := e.do("POST", url, tok, map[string]any{"node_id": old.id})
	e.expectStatus(409, "link_too_old", code, m, "old link")

	// an agent that answers 404 for the route is too old as well
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	got := ackWith(node, wire.FrameAgentAPI, map[string]any{"status": 404})
	code, m = e.do("POST", url, tok, map[string]any{"node_id": node.id})
	<-got
	e.expectStatus(409, "link_too_old", code, m, "old agent")

	// offline server
	node.ws.CloseNow()
	eventually(t, "node offline", func() bool { return nodeStatusOf(e, tok, node.id) != "online" })
	code, m = e.do("POST", url, tok, map[string]any{"node_id": node.id})
	e.expectStatus(409, "node_offline", code, m, "offline")

	code, m = e.do("GET", "/api/connectors", tok, nil)
	e.expectStatus(200, "", code, m, "list")
	if l, _ := m["connectors"].([]any); len(l) != 0 {
		t.Fatalf("failed connects must not leave connectors behind: %v", l)
	}
}
