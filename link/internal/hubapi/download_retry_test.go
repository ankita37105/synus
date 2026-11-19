package hubapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Seen live: right after a hub redeploy the proxy answered 503 for a few seconds and the link
// reported a failed update, which paused the whole rollout. Transient failures are retried.
func TestDownloadRetriesTransient503(t *testing.T) {
	old := DownloadRetryDelays
	DownloadRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { DownloadRetryDelays = old }()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) < 3 {
			http.Error(w, "<html>503</html>", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("X-Synus-Version", "v1")
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	a, err := Download(context.Background(), srv.Client(), srv.URL, "", filepath.Join(t.TempDir(), "f"), 10)
	if err != nil || a.Version != "v1" || n.Load() != 3 {
		t.Fatalf("a=%+v err=%v tries=%d", a, err, n.Load())
	}
}

func TestDownloadDoesNotRetryClientErrors(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		http.Error(w, `{"error":{"code":"invalid_version"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	if _, err := Download(context.Background(), srv.Client(), srv.URL, "", filepath.Join(t.TempDir(), "f"), 10); err == nil || n.Load() != 1 {
		t.Fatalf("err=%v tries=%d", err, n.Load())
	}
}
