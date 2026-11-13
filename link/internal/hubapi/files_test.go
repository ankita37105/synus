package hubapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUploadFile(t *testing.T) {
	var gotTask, gotName, gotBody, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		gotTask = r.FormValue("task_id")
		f, h, _ := r.FormFile("file")
		gotName = h.Filename
		b, _ := io.ReadAll(f)
		gotBody = string(b)
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"file":{"id":"f-1"}}`))
	}))
	defer srv.Close()
	p := filepath.Join(t.TempDir(), "r.txt")
	_ = os.WriteFile(p, []byte("data"), 0o600)
	id, err := UploadFile(context.Background(), nil, srv.URL, "tok", "task-1", p, "", 0)
	if err != nil || id != "f-1" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if gotTask != "task-1" || gotName != "r.txt" || gotBody != "data" || gotAuth != "Bearer tok" {
		t.Fatalf("got %q %q %q %q", gotTask, gotName, gotBody, gotAuth)
	}
}

func TestUploadFileCapsAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Mode") == "" {
			io.Copy(io.Discard, r.Body)
		}
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(`{"error":{"code":"file_too_large","message":"big"}}`))
	}))
	defer srv.Close()
	p := filepath.Join(t.TempDir(), "r.bin")
	_ = os.WriteFile(p, []byte(strings.Repeat("x", 100)), 0o600)
	if _, err := UploadFile(context.Background(), nil, srv.URL, "t", "k", p, "", 10); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("local cap: %v", err)
	}
	if _, err := UploadFile(context.Background(), nil, srv.URL, "t", "k", p, "", 1000); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("hub 413: %v", err)
	}
	if _, err := UploadFile(context.Background(), nil, srv.URL, "t", "k", filepath.Dir(p), "", 0); err == nil {
		t.Fatal("directory must fail")
	}
}

func TestDownloadFileCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/node/files/a1" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", 404)
			return
		}
		_, _ = w.Write([]byte(strings.Repeat("y", 50)))
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "d")
	if err := DownloadFile(context.Background(), nil, srv.URL, "tok", "a1", dest, 100); err != nil {
		t.Fatal(err)
	}
	if err := DownloadFile(context.Background(), nil, srv.URL, "tok", "a1", dest+"2", 10); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("cap: %v", err)
	}
	if _, err := os.Stat(dest + "2"); err == nil {
		t.Fatal("over-cap download must not leave a file")
	}
}
