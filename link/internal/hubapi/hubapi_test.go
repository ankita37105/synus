package hubapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/link/internal/httpx"
)

func TestRegister(t *testing.T) {
	var got RegisterRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/node/register" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got.JoinToken != "good" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":"invalid_token","message":"join token expired"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"node_id":"n1","node_token":"tok"}`))
	}))
	defer srv.Close()
	res, err := Register(context.Background(), nil, srv.URL+"/", RegisterRequest{JoinToken: "good", PubKey: "pk", AgentVersion: "1", Hostname: "h"})
	if err != nil || res.NodeID != "n1" || res.NodeToken != "tok" || got.PubKey != "pk" || got.Hostname != "h" {
		t.Fatalf("%+v %v %+v", res, err, got)
	}
	_, err = Register(context.Background(), nil, srv.URL, RegisterRequest{JoinToken: "bad"})
	if err == nil || !strings.Contains(err.Error(), "join token expired") || strings.Contains(err.Error(), "bad") {
		t.Fatalf("%v", err)
	}
}

func TestDownloadHeadersAndCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer nt" || r.URL.Query().Get("version") != "1.2.3" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("X-Synus-SHA256", "abc123")
		w.Header().Set("X-Synus-Version", "1.2.3")
		w.Header().Set("X-Synus-Manifest", base64.StdEncoding.EncodeToString([]byte(`{"m":1}`)))
		w.Header().Set("X-Synus-Signature", base64.StdEncoding.EncodeToString([]byte("sig")))
		_, _ = w.Write([]byte("tarball-bytes"))
	}))
	defer srv.Close()
	hc := httpx.Client(0, true)
	dest := filepath.Join(t.TempDir(), "b.tgz")
	a, err := Download(context.Background(), hc, BundleURL(srv.URL, "1.2.3"), "nt", dest, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dest)
	if a.SHA256 != "abc123" || a.Version != "1.2.3" || string(a.Manifest) != `{"m":1}` || string(a.Signature) != "sig" || string(b) != "tarball-bytes" {
		t.Fatalf("%+v %q", a, b)
	}
	if _, err := Download(context.Background(), hc, BundleURL(srv.URL, "1.2.3"), "wrong", dest, 1<<20); err == nil {
		t.Fatal("expected auth failure")
	}
	_ = os.Remove(dest)
	if _, err := Download(context.Background(), hc, BundleURL(srv.URL, "1.2.3"), "nt", dest, 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size cap not enforced: %v", err)
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("oversized download left a partial file")
	}
}

func TestRegisterSendsFingerprint(t *testing.T) {
	var got RegisterRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"node_id":"n1","node_token":"tok"}`))
	}))
	defer srv.Close()
	if _, err := Register(context.Background(), nil, srv.URL, RegisterRequest{JoinToken: "j", PubKey: "pk", PubKeyFingerprint: "AAAA-BBBB"}); err != nil {
		t.Fatal(err)
	}
	if got.PubKeyFingerprint != "AAAA-BBBB" {
		t.Fatalf("%+v", got)
	}
}
