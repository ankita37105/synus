package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

const repoCatalog = "../../../connectors-catalog/catalog.json"

func canonicalJSON(t *testing.T, b []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(v)
	return string(out)
}

// The embedded copy must match the repo-root catalog (refresh: go generate).
func TestEmbeddedCatalogInSync(t *testing.T) {
	es, ver, err := parseCatalog(embeddedCatalog)
	if err != nil || len(es) == 0 || ver == "" {
		t.Fatalf("embedded catalog: %d entries, version %q, %v", len(es), ver, err)
	}
	b, err := os.ReadFile(repoCatalog)
	if err != nil {
		t.Skipf("repo catalog not present: %v", err)
	}
	if canonicalJSON(t, b) != canonicalJSON(t, embeddedCatalog) {
		t.Fatal("internal/connectors/catalog_embedded.json is out of date; run `go generate ./internal/connectors/`")
	}
}

func TestRealCatalogParses(t *testing.T) {
	es, err := ParseCatalog(embeddedCatalog)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	templated := 0
	for _, e := range es {
		kinds[e.Kind]++
		if e.URLTemplate {
			templated++
			if len(e.Params) == 0 {
				t.Errorf("%s: template without params", e.ID)
			}
		}
		if e.Kind != KindNodeLocal && len(e.Params) == 0 && !strings.HasPrefix(e.MCPURL, "https://") {
			t.Errorf("%s: non-https mcp_url %s", e.ID, e.MCPURL)
		}
	}
	if len(es) < 100 || kinds[KindRemoteOAuth] == 0 || kinds[KindRemoteKey] == 0 || kinds[KindNodeLocal] == 0 || templated == 0 {
		t.Fatalf("unexpected catalog shape: %d entries %v templated=%d", len(es), kinds, templated)
	}
	m, _, _ := newMgr(t, nil, nil)
	m.cat.path = ""
	if m.CatalogVersion() == "" || len(m.Catalog()) == 0 {
		t.Fatal("manager did not load a catalog")
	}
	if e, err := m.CatalogEntry("atlassian-rovo"); err == nil && len(e.Aliases) == 0 {
		t.Error("aliases not parsed")
	}
}

func TestFillTemplate(t *testing.T) {
	ok := []struct {
		tmpl   string
		params map[string]string
		want   string
	}{
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "acme"}, "https://acme.freshdesk.com/mcp"},
		{"https://{shop}/api/ucp/mcp", map[string]string{"shop": "my-shop.myshopify.com"}, "https://my-shop.myshopify.com/api/ucp/mcp"},
		{"https://{kibana_host}/x", map[string]string{"kibana_host": "k.example.com:9243"}, "https://k.example.com:9243/x"},
		{"https://<MAKE_ZONE>/mcp/v2", map[string]string{"MAKE_ZONE": "eu2.make.com"}, "https://eu2.make.com/mcp/v2"},
		{"https://h.example/api/v2/databases/{database}/schemas/{schema}/mcp-servers/{name}",
			map[string]string{"database": "DB_1", "schema": "public", "name": "my.server"},
			"https://h.example/api/v2/databases/DB_1/schemas/public/mcp-servers/my.server"},
		{"https://plain.example/mcp", nil, "https://plain.example/mcp"},
	}
	for _, c := range ok {
		got, err := fillTemplate(c.tmpl, c.params)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q %v, want %q", c.tmpl, got, err, c.want)
		}
	}
	bad := []struct {
		tmpl   string
		params map[string]string
	}{
		{"https://<subdomain>.freshdesk.com/mcp", nil},                                                          // missing
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "evil.com/"}},                  // slash
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "a@evil.com"}},                 // userinfo
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "a#"}},                         // fragment
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "a b"}},                        // space
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "a..b"}},                       // dots
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "a", "extra": "b"}},            // unknown
		{"https://<subdomain>.freshdesk.com/mcp", map[string]string{"subdomain": "a:99"}},                       // port in partial host
		{"https://{shop}/x", map[string]string{"shop": "evil.com/path?x="}},                                     //
		{"https://{shop}/x", map[string]string{"shop": "evil.com:99999999999"}},                                 //
		{"https://h.example/{name}", map[string]string{"name": ".."}},                                           // traversal
		{"https://h.example/{name}", map[string]string{"name": "a/b"}},                                          //
		{"https://h.example/{name}", map[string]string{"name": "a%2fb"}},                                        //
		{"https://h.example/{name}/{name2}", map[string]string{"name": "x", "name2": strings.Repeat("a", 129)}}, // long
		{"https://plain.example/mcp", map[string]string{"x": "y"}},                                              // unknown on plain
	}
	for _, c := range bad {
		if got, err := fillTemplate(c.tmpl, c.params); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("%s %v: got %q %v, want ErrInvalidArgs", c.tmpl, c.params, got, err)
		}
	}
}

func TestCatalogAuthMapping(t *testing.T) {
	cases := []struct {
		e                  CatalogEntry
		secret             string
		mode, header, want string
	}{
		{CatalogEntry{AuthHeader: "x-api-key"}, "k", AuthHeader, "x-api-key", "k"},
		{CatalogEntry{AuthHeader: "Authorization", KeyLabel: "API key (Bearer)"}, "tok", AuthBearer, "", "tok"},
		{CatalogEntry{AuthHeader: "Authorization", KeyLabel: "x"}, "Bearer tok", AuthBearer, "", "tok"},
		{CatalogEntry{AuthHeader: "Authorization", KeyLabel: "sent as 'Authorization: Token token=<key>'"}, "abc", AuthHeader, "Authorization", "Token token=abc"},
		{CatalogEntry{AuthHeader: "Authorization", KeyLabel: "Token token=<key>"}, "Token token=abc", AuthHeader, "Authorization", "Token token=abc"},
		{CatalogEntry{AuthHeader: "Authorization", KeyLabel: "Freshdesk API key (raw value, no 'Bearer' prefix)"}, "rawkey", AuthHeader, "Authorization", "rawkey"},
		{CatalogEntry{AuthHeader: "Authorization", KeyLabel: "Elastic API key (header value 'ApiKey <base64 key>')"}, "b64", AuthHeader, "Authorization", "ApiKey b64"},
		{CatalogEntry{AuthHeader: "Authorization", KeyLabel: "Basic <base64(KEY_ID:KEY_SECRET)>"}, "b64", AuthHeader, "Authorization", "Basic b64"},
		{CatalogEntry{}, "tok", AuthBearer, "", "tok"},
	}
	for i, c := range cases {
		mode, header, val := catalogAuth(c.e, c.secret)
		if mode != c.mode || header != c.header || val != c.want {
			t.Errorf("case %d: got %s %q %q, want %s %q %q", i, mode, header, val, c.mode, c.header, c.want)
		}
	}
}

func TestCatalogTemplatedConnect(t *testing.T) {
	f := newFakeMCP(t, false, "Token token=k-1")
	g := newFakeMCP(t, false, "")
	host := strings.TrimPrefix(f.srv.URL, "http://") // 127.0.0.1:port (allowPrivate in tests)
	path := t.TempDir() + "/catalog.json"
	doc := fmt.Sprintf(`{"version":"v1","connectors":[
	 {"id":"pd","name":"PD","kind":"remote_key","mcp_url":"http://{host}/mcp","auth_header":"Authorization","key_label":"sent as 'Authorization: Token token=<key>'"},
	 {"id":"hybrid","name":"Hybrid","kind":"remote_oauth","mcp_url":"http://{host}/mcp","auth_header":"Authorization","key_label":"Token token=<key>"},
	 {"id":"open","name":"Open","kind":"remote_key","mcp_url":"%s/mcp"}
	]}`, g.srv.URL)
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _, _ := newMgr(t, nil, func(c *Config) { c.CatalogPath = path })
	if m.CatalogVersion() != "v1" {
		t.Fatalf("version %q", m.CatalogVersion())
	}
	e, _ := m.CatalogEntry("pd")
	if !e.URLTemplate || len(e.Params) != 1 || e.Params[0] != "host" {
		t.Fatalf("%+v", e)
	}
	ctx := context.Background()
	if _, err := m.ConnectCatalog(ctx, "u1", "pd", CatalogConnectInput{Binding: tb, Secret: "k-1"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("missing param: %v", err)
	}
	if _, err := m.ConnectCatalog(ctx, "u1", "pd", CatalogConnectInput{Binding: tb, Secret: "k-1", Params: map[string]string{"host": host + "/evil"}}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("bad param: %v", err)
	}
	res, err := m.ConnectCatalog(ctx, "u1", "pd", CatalogConnectInput{Binding: tb, Secret: "k-1", Params: map[string]string{"host": host}})
	if err != nil || res.Connector == nil || res.Connector.MCPURL != f.srv.URL+"/mcp" || res.Connector.MCPHeader != "Authorization" {
		t.Fatalf("%+v %v", res, err)
	}
	if sec, _ := m.MCPSecret(ctx, "u1", res.Connector.ID); sec != "Token token=k-1" {
		t.Fatalf("stored credential %q", sec)
	}
	// remote_oauth entry with a key fallback uses the key when one is sent.
	res, err = m.ConnectCatalog(ctx, "u1", "hybrid", CatalogConnectInput{Binding: tb, Secret: "k-1", Params: map[string]string{"host": host}, Label: "H2"})
	if err != nil || res.Connector == nil {
		t.Fatalf("hybrid: %+v %v", res, err)
	}
	// A remote_key entry that declares no key needs none.
	if res, err := newOpen(t, m, "open"); err != nil || res.Connector == nil || res.Connector.MCPAuth != AuthNone {
		t.Fatalf("open: %+v %v", res, err)
	}
	// Strict (production) mode refuses a template filled with a private host.
	strict, _, _ := newMgr(t, nil, func(c *Config) {
		c.CatalogPath = path
		c.AllowPrivate = false
	})
	if _, err := strict.ConnectCatalog(ctx, "u1", "pd", CatalogConnectInput{Binding: tb, Secret: "k", Params: map[string]string{"host": "169.254.169.254"}}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("metadata host: %v", err)
	}
	if _, err := strict.ConnectCatalog(ctx, "u1", "pd", CatalogConnectInput{Binding: tb, Secret: "k", Params: map[string]string{"host": "127.0.0.1:80"}}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("loopback host: %v", err)
	}
}

func newOpen(t *testing.T, m *Manager, id string) (CatalogConnectResult, error) {
	t.Helper()
	return m.ConnectCatalog(context.Background(), "u2", id, CatalogConnectInput{Binding: tb})
}

func TestParseCatalogForms(t *testing.T) {
	arr, err := ParseCatalog([]byte(`[{"id":"a","name":"A","kind":"node_local"}]`))
	if err != nil || len(arr) != 1 {
		t.Fatalf("array form: %v %v", arr, err)
	}
	obj, err := ParseCatalog([]byte(`{"version":"x","connectors":[{"id":"a","name":"A","kind":"node_local"}]}`))
	if err != nil || len(obj) != 1 {
		t.Fatalf("object form: %v %v", obj, err)
	}
	if _, err := ParseCatalog(bytes.Repeat([]byte("{"), 3)); err == nil {
		t.Fatal("garbage accepted")
	}
}
