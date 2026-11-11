package update

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/hubapi"
)

// OSLinkEnv is the host implementation of LinkEnv. It lives entirely in the link state
// dir: the verified binary is staged at StagedPath and the request file at RequestPath is
// the trigger of the root-owned synus-link-swap.path unit. Link never writes outside its
// own state dir and never needs privileges.
type OSLinkEnv struct {
	Version      string // running link version
	HubURL       string
	NodeToken    string
	HTTP         *http.Client
	DownloadTo   string // download target (link tmp dir)
	StagedPath   string // <link state>/tmp/synus-link.new
	RequestPath  string // <link state>/ctl/swap-link-request
	GOOS, GOARCH string // default: this binary's
}

// CurrentVersion implements LinkEnv.
func (o *OSLinkEnv) CurrentVersion() string { return o.Version }

// FetchLink implements LinkEnv.
func (o *OSLinkEnv) FetchLink(ctx context.Context, version string) (*hubapi.Artifact, error) {
	if !ValidVersion(version) {
		return nil, errors.New("invalid version")
	}
	goos, goarch := o.GOOS, o.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	dir := o.DownloadTo
	if dir == "" {
		dir = filepath.Dir(o.StagedPath)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dest := filepath.Join(dir, "synus-link.download")
	_ = os.Remove(dest)
	a, err := hubapi.Download(ctx, o.HTTP, hubapi.LinkBinaryURL(o.HubURL, goos, goarch), o.NodeToken, dest, hubapi.MaxLinkBytes)
	if err != nil {
		_ = os.Remove(dest)
		return nil, err
	}
	return a, nil
}

// SHA256 implements LinkEnv.
func (o *OSLinkEnv) SHA256(path string) (string, error) { return FileSHA256(path) }

// Cleanup implements LinkEnv.
func (o *OSLinkEnv) Cleanup(path string) { _ = os.Remove(path) }

// Stage implements LinkEnv: atomic rename to the fixed staged path, mode 0600 (the helper
// installs it 0755 root:root after copying and re-hashing it).
func (o *OSLinkEnv) Stage(path string) error {
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	_ = os.Remove(o.StagedPath)
	return os.Rename(path, o.StagedPath)
}

// SwapRequest is the content of the request file the root swap helper reads.
type SwapRequest struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// RequestSwap implements LinkEnv. Writing the file (atomically; PathModified fires) starts
// synus-link-swap.service as root.
func (o *OSLinkEnv) RequestSwap(version, sha string) error {
	b, err := json.Marshal(SwapRequest{Version: version, SHA256: sha})
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(o.RequestPath, append(b, '\n'), 0o600)
}
