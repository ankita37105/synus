// Package update installs a hub-provided agent bundle side by side with the
// current one, switches over, health-checks and rolls back on failure.
//
// Every bundle must carry a release manifest signed with the offline release key
// pinned on this node (docs/SYNUS-API.md, "Signed releases"). The manifest binds the
// version, the sha256 and a monotonically increasing seq; seq <= the last installed
// seq is refused, so a compromised hub cannot push old, vulnerable bundles.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/hubapi"
	"github.com/synus/link/internal/release"
)

// Env is everything Updater needs from the host; tests provide a fake.
type Env interface {
	// CurrentVersion is the active agent version ("" if none).
	CurrentVersion() (string, error)
	// Fetch downloads the bundle for version (with its release headers).
	Fetch(ctx context.Context, version string) (*hubapi.Artifact, error)
	// SHA256 returns the lowercase hex digest of a local file.
	SHA256(path string) (string, error)
	// Cleanup removes a downloaded file.
	Cleanup(path string)
	// Extract unpacks the verified tarball (sha256 already checked) into versions/<version>.
	Extract(ctx context.Context, tarball, version, sha256 string) error
	// Install runs the installer hook for versions/<version>.
	Install(ctx context.Context, version string) error
	// Activate atomically points `current` at versions/<version>.
	Activate(version string) error
	// RemoveVersion deletes versions/<version>.
	RemoveVersion(version string) error
	// RestartAgent restarts the agent service and returns once the new process is up
	// (or the restart failed).
	RestartAgent(ctx context.Context) error
	// Health returns nil when the agent API answers GET /health.
	Health(ctx context.Context) error
}

// SeqStore persists the last successfully installed agent release.
type SeqStore interface {
	AgentRelease() (version string, seq uint64, err error)
	SetAgentRelease(version string, seq uint64) error
}

// Result describes what Apply did.
type Result struct {
	Version    string // version now active
	Previous   string // version active before the update
	RolledBack bool
}

// Error carries a short public code (sent to the hub) and the detailed cause (journal only).
type Error struct {
	Code string
	Err  error
}

func (e *Error) Error() string { return e.Code + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// Public returns the generic, hub-safe description of err (L4: no paths, command
// output or internal details leave the node).
func Public(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return "update failed: " + e.Code
	}
	return "update failed"
}

func fail(code string, err error) error { return &Error{Code: code, Err: err} }

// Updater serialises updates.
type Updater struct {
	Env Env
	// Key is the pinned release public key. Without one every update is refused.
	Key            ed25519.PublicKey
	Seq            SeqStore
	Log            *slog.Logger
	HealthAttempts int           // default 30
	HealthInterval time.Duration // default 2s
	// Sleep waits d or until ctx ends; tests replace it.
	Sleep func(ctx context.Context, d time.Duration)

	mu sync.Mutex
}

var (
	versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	shaRe     = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// ValidVersion reports whether v is a safe directory name (no separators or dots-only).
func ValidVersion(v string) bool { return versionRe.MatchString(v) && !strings.Contains(v, "..") }

// BundleFileName is the file name the release manifest of an agent bundle must carry.
func BundleFileName(version string) string { return "synus-agent-" + version + ".tar.gz" }

func (u *Updater) sleep(ctx context.Context, d time.Duration) {
	if u.Sleep != nil {
		u.Sleep(ctx, d)
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (u *Updater) log() *slog.Logger {
	if u.Log != nil {
		return u.Log
	}
	return slog.Default()
}

// waitHealthy polls Env.Health until it succeeds or attempts run out.
func (u *Updater) waitHealthy(ctx context.Context) error {
	attempts, interval := u.HealthAttempts, u.HealthInterval
	if attempts <= 0 {
		attempts = 30
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	var last error
	for i := 0; i < attempts; i++ {
		if last = u.Env.Health(ctx); last == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		u.sleep(ctx, interval)
	}
	return fmt.Errorf("agent did not become healthy: %w", last)
}

// verify checks the release signature and binds the manifest to the request.
func (u *Updater) verify(a *hubapi.Artifact, version, frameSHA, prev string) (release.Manifest, error) {
	if len(u.Key) != ed25519.PublicKeySize {
		return release.Manifest{}, fail("no_release_key", release.ErrNoPinnedKey)
	}
	if len(a.Manifest) == 0 || len(a.Signature) == 0 {
		return release.Manifest{}, fail("unsigned", release.ErrUnsigned)
	}
	m, err := release.Verify(u.Key, a.Manifest, a.Signature)
	if err != nil {
		return m, fail("bad_signature", err)
	}
	if m.Version != version || m.File != BundleFileName(version) {
		return m, fail("manifest_mismatch", fmt.Errorf("signed manifest is for %s (%s), not %s", m.Version, m.File, version))
	}
	if !strings.EqualFold(m.SHA256, frameSHA) {
		return m, fail("manifest_mismatch", errors.New("update frame sha256 differs from the signed manifest"))
	}
	var lastSeq uint64
	if u.Seq != nil {
		_, s, err := u.Seq.AgentRelease()
		if err != nil {
			return m, fail("state_error", err)
		}
		lastSeq = s
	}
	if err := release.CheckSeq(m, lastSeq, prev); err != nil {
		return m, fail("downgrade_refused", err)
	}
	return m, nil
}

// Apply downloads, verifies, installs and activates version. On any failure after
// the switch it restores the previous version. The returned Result is meaningful even on error.
func (u *Updater) Apply(ctx context.Context, version, sha256 string) (Result, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	res := Result{}
	if !ValidVersion(version) {
		return res, fail("invalid_request", errors.New("invalid version string"))
	}
	if !shaRe.MatchString(sha256) {
		return res, fail("invalid_request", errors.New("invalid sha256 (want 64 hex chars)"))
	}
	prev, err := u.Env.CurrentVersion()
	if err != nil {
		return res, fail("state_error", fmt.Errorf("read current version: %w", err))
	}
	res.Previous, res.Version = prev, prev

	if prev == version {
		if err := u.waitHealthy(ctx); err != nil {
			return res, fail("unhealthy", fmt.Errorf("version %s is already active but unhealthy: %w", version, err))
		}
		return res, nil
	}
	if len(u.Key) != ed25519.PublicKeySize {
		// Refuse before downloading anything.
		return res, fail("no_release_key", release.ErrNoPinnedKey)
	}

	a, err := u.Env.Fetch(ctx, version)
	if err != nil {
		return res, fail("download_failed", err)
	}
	defer u.Env.Cleanup(a.Path)
	m, err := u.verify(a, version, sha256, prev)
	if err != nil {
		return res, err
	}
	got, err := u.Env.SHA256(a.Path)
	if err != nil {
		return res, fail("download_failed", fmt.Errorf("hash bundle: %w", err))
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(got)), []byte(m.SHA256)) != 1 {
		return res, fail("sha256_mismatch", errors.New("bundle sha256 does not match the signed manifest"))
	}

	if err := u.Env.Extract(ctx, a.Path, version, m.SHA256); err != nil {
		_ = u.Env.RemoveVersion(version)
		return res, fail("extract_failed", err)
	}
	if err := u.Env.Install(ctx, version); err != nil {
		_ = u.Env.RemoveVersion(version)
		return res, fail("install_failed", err)
	}

	if err := u.Env.Activate(version); err != nil {
		_ = u.Env.RemoveVersion(version)
		return res, fail("activate_failed", err)
	}
	res.Version = version
	switchErr := u.Env.RestartAgent(ctx)
	if switchErr == nil {
		switchErr = u.waitHealthy(ctx)
	}
	if switchErr == nil {
		if u.Seq != nil {
			if err := u.Seq.SetAgentRelease(version, m.Seq); err != nil {
				u.log().Error("could not record installed release seq", "error", err)
			}
		}
		u.log().Info("agent updated", "version", version, "previous", prev, "seq", m.Seq)
		return res, nil
	}

	u.log().Error("new agent version failed; rolling back", "version", version, "previous", prev, "error", switchErr)
	if prev == "" {
		return res, fail("health_failed", fmt.Errorf("new version failed and there is no previous version to roll back to: %w", switchErr))
	}
	// Rollback must still work if the caller's ctx was the thing that expired.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()
	if err := u.Env.Activate(prev); err != nil {
		return res, fail("rollback_failed", fmt.Errorf("new version failed (%v) and rollback failed: %w", switchErr, err))
	}
	res.Version, res.RolledBack = prev, true
	rbErr := u.Env.RestartAgent(rctx)
	if rbErr == nil {
		rbErr = u.waitHealthy(rctx)
	}
	_ = u.Env.RemoveVersion(version)
	if rbErr != nil {
		return res, fail("rollback_unhealthy", fmt.Errorf("new version failed (%v); rolled back to %s but it is not healthy: %w", switchErr, prev, rbErr))
	}
	return res, fail("health_failed_rolled_back", fmt.Errorf("new version failed (%v); rolled back to %s", switchErr, prev))
}
