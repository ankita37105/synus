package connectors

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// legacySSEServer is a fake 2024-11-05 MCP server: Streamable HTTP POSTs to
// the base path get 405, GET opens an SSE stream.
func legacySSEServer(t *testing.T, endpoint func(base string) string, wantAuth string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	streams := map[string]chan string{}
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/sse", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if wantAuth != "" && r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		ch := make(chan string, 16)
		sid := "s1"
		mu.Lock()
		streams[sid] = ch
		mu.Unlock()
		fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", endpoint(srv.URL)+"?sessionId="+sid)
		fl.Flush()
		for {
			select {
			case m := <-ch:
				fmt.Fprintf(w, "event: message\ndata: %s\n\n", m)
				fl.Flush()
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("/messages", func(w http.ResponseWriter, r *http.Request) {
		if wantAuth != "" && r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		json.Unmarshal(b, &req)
		w.WriteHeader(http.StatusAccepted)
		if req.ID == nil {
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2024-11-05","capabilities":{},"serverInfo":{"name":"x","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"alpha"},{"name":"beta"}]}`
		default:
			result = `{}`
		}
		mu.Lock()
		ch := streams[r.URL.Query().Get("sessionId")]
		mu.Unlock()
		if ch != nil {
			ch <- fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, *req.ID, result)
		}
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestListMCPToolsLegacySSEFallback(t *testing.T) {
	srv := legacySSEServer(t, func(base string) string { return "/messages" }, "Bearer tok")
	m, _, _ := newMgr(t, nil, nil)
	names, err := m.ListMCPTools(context.Background(), srv.URL+"/sse", AuthBearer, "", "tok")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "alpha,beta" {
		t.Fatalf("names = %v", names)
	}
	// absolute same-origin endpoint also works
	srv2 := legacySSEServer(t, func(base string) string { return base + "/messages" }, "")
	names, err = m.ListMCPTools(context.Background(), srv2.URL+"/sse", AuthNone, "", "")
	if err != nil || len(names) != 2 {
		t.Fatalf("abs endpoint: %v %v", names, err)
	}
}

func TestListMCPToolsLegacySSEBadAuth(t *testing.T) {
	srv := legacySSEServer(t, func(base string) string { return "/messages" }, "Bearer tok")
	m, _, _ := newMgr(t, nil, nil)
	if _, err := m.ListMCPTools(context.Background(), srv.URL+"/sse", AuthBearer, "", "wrong"); err == nil {
		t.Fatal("expected credential rejection")
	}
}

func TestListMCPToolsLegacySSERejectsCrossOriginEndpoint(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("cross-origin endpoint must never be contacted")
	}))
	defer other.Close()
	srv := legacySSEServer(t, func(base string) string { return other.URL + "/messages" }, "")
	m, _, _ := newMgr(t, nil, nil)
	_, err := m.ListMCPTools(context.Background(), srv.URL+"/sse", AuthNone, "", "")
	if err == nil || !strings.Contains(err.Error(), "different origin") {
		t.Fatalf("err = %v", err)
	}
}

func TestListMCPToolsLegacySSEGuardsPrivate(t *testing.T) {
	srv := legacySSEServer(t, func(base string) string { return "/messages" }, "")
	m, _, _ := newMgr(t, nil, func(c *Config) { c.AllowPrivate = false })
	if _, err := m.ListMCPTools(context.Background(), srv.URL+"/sse", AuthNone, "", ""); err == nil {
		t.Fatal("private address must be refused")
	}
}
