package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/hubapi"
	"github.com/synus/link/internal/spool"
)

// SpoolEnv is the Env synus-link uses on installed nodes: downloads and signature
// checks happen in link (its own user and state dir), while every change inside
// the agent home is a spool job executed as the agent user.
type SpoolEnv struct {
	HubURL    string
	NodeToken string
	HTTP      *http.Client
	TmpDir    string // link-private download dir
	Spool     *spool.Client
	Seq       SeqStore
	Agent     *hermes.Client
	Services  *Services
}

const (
	extractTimeout = 15 * time.Minute
	installTimeout = 40 * time.Minute
	shortTimeout   = 5 * time.Minute
)

// CurrentVersion is the version link last installed (link cannot read the agent home).
func (s *SpoolEnv) CurrentVersion() (string, error) {
	if s.Seq == nil {
		return "", nil
	}
	v, _, err := s.Seq.AgentRelease()
	return v, err
}

// Fetch downloads into the link-private tmp dir.
func (s *SpoolEnv) Fetch(ctx context.Context, version string) (*hubapi.Artifact, error) {
	return fetchBundle(ctx, s.HTTP, s.HubURL, s.NodeToken, s.TmpDir, version)
}

// SHA256 hashes a file.
func (s *SpoolEnv) SHA256(path string) (string, error) { return FileSHA256(path) }

// Cleanup deletes the download.
func (s *SpoolEnv) Cleanup(path string) { _ = os.Remove(path) }

// Extract copies the verified bundle into the spool and asks the apply side to unpack it.
func (s *SpoolEnv) Extract(ctx context.Context, tarball, version, sha string) error {
	if !ValidVersion(version) {
		return errors.New("invalid version")
	}
	name := "bundle-" + version + ".tar.gz"
	dst, err := spool.BlobPath(s.Spool.Dir, name)
	if err != nil {
		return err
	}
	if err := copyShared(tarball, dst); err != nil {
		return err
	}
	defer os.Remove(dst)
	return s.Spool.Do(ctx, spool.Job{Op: spool.OpExtract, Version: version, Blob: name, SHA256: sha}, extractTimeout)
}

func copyShared(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	_ = os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := out.Chmod(0o640); err != nil { // explicit: UMask=0077 must not hide it from apply
		_ = out.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// Install runs the bundle's installer as the agent user.
func (s *SpoolEnv) Install(ctx context.Context, version string) error {
	return s.Spool.Do(ctx, spool.Job{Op: spool.OpInstall, Version: version}, installTimeout)
}

// Activate switches `current` as the agent user.
func (s *SpoolEnv) Activate(version string) error {
	return s.Spool.Do(context.Background(), spool.Job{Op: spool.OpActivate, Version: version}, shortTimeout)
}

// RemoveVersion deletes a version as the agent user.
func (s *SpoolEnv) RemoveVersion(version string) error {
	return s.Spool.Do(context.Background(), spool.Job{Op: spool.OpRemoveVersion, Version: version}, shortTimeout)
}

// RestartAgent restarts through the trigger and waits for a new process.
func (s *SpoolEnv) RestartAgent(ctx context.Context) error {
	if s.Services == nil {
		return errors.New("no service manager configured")
	}
	return s.Services.RestartAgent(ctx)
}

// Health calls the agent's /health.
func (s *SpoolEnv) Health(ctx context.Context) error {
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.Agent.Health(hctx)
}
