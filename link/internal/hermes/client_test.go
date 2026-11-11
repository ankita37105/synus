package hermes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSSE(t *testing.T) {
	stream := ": open\n\n" +
		"id: 0\ndata: {\"event\":\"message.delta\",\"delta\":\"hi\",\"seq\":0}\n\n" +
		": keepalive\n\n" +
		"data: {\"event\":\"tool.started\",\"tool\":\"terminal\",\"seq\":1}\n\n" +
		"data: not-json\n\n" +
		"id: 5\ndata: {\"event\":\"run.completed\",\"output\":\"done\"}\n\n" +
		": stream closed\n\n"
	var got []Event
	if err := ParseSSE(strings.NewReader(stream), func(e Event) bool { got = append(got, e); return true }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d events: %+v", len(got), got)
	}
	if got[0].Name != "message.delta" || got[0].Str("delta") != "hi" || got[0].Seq != 0 {
		t.Fatalf("%+v", got[0])
	}
	if got[1].Seq != 1 { // seq falls back to the payload field
		t.Fatalf("%+v", got[1])
	}
	if got[2].Seq != 5 || got[2].Str("output") != "done" {
		t.Fatalf("%+v", got[2])
	}
}

func TestParseSSEStopsWhenCallbackSaysSo(t *testing.T) {
	n := 0
	_ = ParseSSE(strings.NewReader("data: {\"event\":\"a\"}\n\ndata: {\"event\":\"b\"}\n\n"), func(Event) bool { n++; return false })
	if n != 1 {
		t.Fatal(n)
	}
}

func TestClientAuthAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k1" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid API key","code":"invalid_api_key"}}`))
			return
		}
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"run_id":"run_abc","status":"started"}`))
	}))
	defer srv.Close()
	good := &Client{BaseURL: srv.URL, Key: func() string { return "k1" }}
	id, err := good.StartRun(context.Background(), RunRequest{Input: "x"})
	if err != nil || id != "run_abc" {
		t.Fatal(id, err)
	}
	bad := &Client{BaseURL: srv.URL, Key: func() string { return "nope" }}
	_, err = bad.StartRun(context.Background(), RunRequest{Input: "x"})
	ae, ok := err.(*APIError)
	if !ok || ae.Status != 401 || ae.Code != "invalid_api_key" {
		t.Fatalf("%v", err)
	}
}

func TestFromHome(t *testing.T) {
	home := t.TempDir()
	c := FromHome(home, "")
	if c.BaseURL != "http://127.0.0.1:8650" || c.Key() != "" {
		t.Fatalf("defaults: %s", c.BaseURL)
	}
	_ = os.WriteFile(filepath.Join(home, ".env"), []byte("API_SERVER_PORT=9999\nAPI_SERVER_HOST=0.0.0.0\nAPI_SERVER_KEY=abc\n"), 0o600)
	c = FromHome(home, "")
	if c.BaseURL != "http://127.0.0.1:9999" || c.Key() != "abc" {
		t.Fatalf("%s %s", c.BaseURL, c.Key())
	}
	// Key is re-read each call.
	_ = os.WriteFile(filepath.Join(home, ".env"), []byte("API_SERVER_KEY=rotated\n"), 0o600)
	if c.Key() != "rotated" {
		t.Fatal("key not re-read")
	}
	// A non-loopback host in .env is ignored; the key file wins over .env.
	_ = os.WriteFile(filepath.Join(home, ".env"), []byte("API_SERVER_HOST=evil.example\nAPI_SERVER_KEY=envkey\n"), 0o600)
	kf := filepath.Join(home, "agent-api-key")
	_ = os.WriteFile(kf, []byte("filekey\n"), 0o600)
	c = FromHome(home, kf)
	if c.BaseURL != "http://127.0.0.1:8650" || c.Key() != "filekey" {
		t.Fatalf("%s %s", c.BaseURL, c.Key())
	}
}

func TestTerminal(t *testing.T) {
	for _, s := range []string{"completed", "failed", "cancelled", "interrupted"} {
		if !Terminal(s) {
			t.Error(s)
		}
	}
	if Terminal("running") || Terminal("waiting_for_approval") || Terminal("stopping") {
		t.Error("non-terminal reported terminal")
	}
}
