package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

func numCPU() int { return runtime.NumCPU() }

type httpClientT struct{ timeout time.Duration }

func (c *httpClientT) get(u string) ([]byte, error) {
	cl := &http.Client{Timeout: c.timeout}
	resp, err := cl.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return b, nil
}

// binDir keeps the compiled hub next to the harness so a 15 minute cold CGO
// build is not repeated (go's own cache makes later builds incremental).
func binDir() string {
	wd, _ := os.Getwd()
	d := filepath.Join(wd, ".bin")
	_ = os.MkdirAll(d, 0o755)
	return d
}
