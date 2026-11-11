package httpx

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRedirectToHTTPRejected(t *testing.T) {
	// A TLS hub that redirects to plain http must not be followed.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("leak")) }))
	defer plain.Close()
	hub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer hub.Close()
	c := Client(0, false)
	c.Transport = hub.Client().Transport // trust the test CA
	_, err := c.Get(hub.URL)
	if err == nil || !strings.Contains(err.Error(), "non-https") {
		t.Fatalf("expected redirect refusal, got %v", err)
	}
}

func TestRedirectDropsAuthorizationOnHostChange(t *testing.T) {
	cr := CheckRedirect(false)
	orig, _ := http.NewRequest("GET", "https://hub.example/api", nil)
	orig.Header.Set("Authorization", "Bearer node-token")
	same, _ := http.NewRequest("GET", "https://hub.example/other", nil)
	same.Header.Set("Authorization", "Bearer node-token")
	if err := cr(same, []*http.Request{orig}); err != nil || same.Header.Get("Authorization") == "" {
		t.Fatalf("same host: %v auth=%q", err, same.Header.Get("Authorization"))
	}
	other, _ := http.NewRequest("GET", "https://cdn.hub.example/blob", nil)
	other.Header.Set("Authorization", "Bearer node-token")
	if err := cr(other, []*http.Request{orig}); err != nil {
		t.Fatal(err)
	}
	if other.Header.Get("Authorization") != "" {
		t.Fatal("Authorization forwarded to a different host (even a subdomain)")
	}
	ftp := &http.Request{URL: &url.URL{Scheme: "ftp", Host: "x"}, Header: http.Header{}}
	if err := cr(ftp, []*http.Request{orig}); err == nil {
		t.Fatal("non-http scheme followed")
	}
	via := make([]*http.Request, MaxRedirects)
	for i := range via {
		via[i] = orig
	}
	if err := cr(same, via); err == nil {
		t.Fatal("redirect limit not enforced")
	}
}

func TestInsecureDevLoopbackOnly(t *testing.T) {
	cr := CheckRedirect(true)
	orig, _ := http.NewRequest("GET", "http://127.0.0.1:1/api", nil)
	loop, _ := http.NewRequest("GET", "http://localhost:2/x", nil)
	if err := cr(loop, []*http.Request{orig}); err != nil {
		t.Fatal(err)
	}
	remote, _ := http.NewRequest("GET", "http://evil.example/x", nil)
	if err := cr(remote, []*http.Request{orig}); err == nil {
		t.Fatal("http redirect to a remote host followed in insecure-dev mode")
	}
}
