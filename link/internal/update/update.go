// Package update installs hub-announced updates of the Synus Agent bundle and of the
// synus-link binary.
//
// Trust model (docs/SYNUS-API.md, "Updates v3"): the hub is trusted over HTTPS, and
// every download is checked against the sha256 the hub announces in the `update` frame
// (and in X-Synus-SHA256). Optionally (docs/RELEASE-SIGNING.md, signature.go), when a
// release public key is configured on the node, the announced version and sha256 must
// also be covered by an ed25519-signed release manifest, so a compromised hub cannot
// push a build that was not signed with the offline release key. Agent bundles are
// installed side by side, health-checked and rolled back automatically. A synus-link
// update is downloaded and verified by link, then handed to a root-owned systemd path
// unit (synus-link-swap) that re-checks the sha256, swaps /usr/local/bin/synus-link and
// restarts the service, keeping the previous binary for rollback.
package update

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/hubapi"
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

// Component names used in `update` frames.
const (
	ComponentAgent = "agent"
	ComponentLink  = "link"
)

// CodePreviouslyFailed is the error code for a version that already failed on this node.
const CodePreviouslyFailed = "version_failed_before"

// StateStore persists the installed agent version and the failed versions.
type StateStore interface {
	AgentVersion() (string, error)
	SetAgentVersion(version string) error
	// Failed returns the version of component that failed here ("" if none).
	Failed(component string) string
	SetFailed(component, version string) error
}

// LinkEnv is what a synus-link self-update needs from the host; tests provide a fake.
type LinkEnv interface {
	// CurrentVersion is the running synus-link version.
	CurrentVersion() string
	// FetchLink downloads the hub's synus-link binary for this OS/arch.
	FetchLink(ctx context.Context, version string) (*hubapi.Artifact, error)
	SHA256(path string) (string, error)
	Cleanup(path string)
	// Stage moves the verified download to the place the root swap helper reads from.
	Stage(path string) error
	// RequestSwap writes the request that triggers the root swap helper.
	RequestSwap(version, sha256 string) error
}

// Result describes what Apply did.
type Result struct {
	Component  string
	Version    string // version now active
	Previous   string // version active before the update
	RolledBack bool
	// Smoke is the post-update smoke run of a new agent version (nil: not run).
	Smoke *SmokeResult
	// Finish, when set, must be called after the ack was sent: it triggers the link swap,
	// which restarts this process.
	Finish func() error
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
	Env   Env
	Link  LinkEnv // nil: synus-link self-update is unsupported
	State StateStore
	Log   *slog.Logger
	// Releases checks updates against the signed release manifest when a release
	// public key is configured (nil: keys are still looked up, and if any exist every
	// update is refused because there is no manifest source; see signature.go).
	Releases       *ReleaseVerifier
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

// Apply handles an `update` frame for component ("agent" or "link"; "" means agent).
// The returned Result is meaningful even on error.
func (u *Updater) Apply(ctx context.Context, component, version, sha256 string) (Result, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if component == "" {
		component = ComponentAgent
	}
	res := Result{Component: component}
	if component != ComponentAgent && component != ComponentLink {
		return res, fail("invalid_request", errors.New("unknown component"))
	}
	if !ValidVersion(version) {
		return res, fail("invalid_request", errors.New("invalid version string"))
	}
	if !shaRe.MatchString(sha256) {
		return res, fail("invalid_request", errors.New("invalid sha256 (want 64 hex chars)"))
	}
	sha256 = strings.ToLower(sha256)
	// A version that failed here is not retried until the hub announces a different one.
	if u.State != nil && u.State.Failed(component) == version {
		return res, fail(CodePreviouslyFailed, fmt.Errorf("%s version %s failed before", component, version))
	}
	var err error
	if component == ComponentLink {
		res, err = u.applyLink(ctx, version, sha256)
	} else {
		res, err = u.applyAgent(ctx, version, sha256)
	}
	res.Component = component
	if u.State != nil {
		var ue *Error
		switch {
		case err == nil && res.Finish == nil:
			// Done (the link swap is only finished once the new binary reconnects: see ReconcileSwap).
			if u.State.Failed(component) != "" {
				_ = u.State.SetFailed(component, "")
			}
		case err != nil && errors.As(err, &ue) && ue.Code != "download_failed" && ue.Code != "state_error" && ue.Code != "invalid_request" &&
			ue.Code != CodeManifestUnavailable && ue.Code != CodeSigningKeyInvalid:
			if serr := u.State.SetFailed(component, version); serr != nil {
				u.log().Error("could not remember the failed version", "error", serr)
			}
		}
	}
	return res, err
}

// checkHeaders compares the hub's X-Synus-* download headers with the update frame.
func checkHeaders(a *hubapi.Artifact, version, sha string) error {
	if a.Version != "" && a.Version != version {
		return fail("version_mismatch", fmt.Errorf("hub served version %s, update frame said %s", a.Version, version))
	}
	if a.SHA256 != "" && !strings.EqualFold(a.SHA256, sha) {
		return fail("sha256_mismatch", errors.New("X-Synus-SHA256 differs from the update frame"))
	}
	return nil
}

func (u *Updater) applyAgent(ctx context.Context, version, sha string) (Result, error) {
	res := Result{}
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

	if err := u.Releases.Check(ctx, ComponentAgent, version, sha); err != nil {
		return res, err
	}
	a, err := u.Env.Fetch(ctx, version)
	if err != nil {
		return res, fail("download_failed", err)
	}
	defer u.Env.Cleanup(a.Path)
	if err := checkHeaders(a, version, sha); err != nil {
		return res, err
	}
	got, err := u.Env.SHA256(a.Path)
	if err != nil {
		return res, fail("download_failed", fmt.Errorf("hash bundle: %w", err))
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(got)), []byte(sha)) != 1 {
		return res, fail("sha256_mismatch", errors.New("bundle sha256 does not match the announced sha256"))
	}

	if err := u.Env.Extract(ctx, a.Path, version, sha); err != nil {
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
	if s, ok := u.Env.(Smoker); ok && switchErr == nil {
		// One real agent turn; only an agent-side failure rolls back (missing model = skipped).
		sr := s.Smoke(ctx)
		res.Smoke = &sr
		u.log().Info("agent smoke run", "version", version, "status", sr.Status, "reason", sr.Reason, "cause", sr.Cause)
		if sr.Failed() {
			switchErr = fmt.Errorf("smoke run failed: %s: %v", sr.Reason, sr.Cause)
		}
	}
	if switchErr == nil {
		if u.State != nil {
			if err := u.State.SetAgentVersion(version); err != nil {
				u.log().Error("could not record installed agent version", "error", err)
			}
		}
		u.log().Info("agent updated", "version", version, "previous", prev)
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

// applyLink downloads and verifies the new synus-link binary. The swap itself is done
// by a root-owned systemd path unit (see package doc); the caller triggers it through
// Result.Finish after the ack was sent, because the swap restarts this very process.
func (u *Updater) applyLink(ctx context.Context, version, sha string) (Result, error) {
	res := Result{}
	if u.Link == nil {
		return res, fail("unsupported", errors.New("link self-update is not configured"))
	}
	cur := u.Link.CurrentVersion()
	res.Previous, res.Version = cur, cur
	if cur == version {
		return res, nil
	}
	if err := u.Releases.Check(ctx, ComponentLink, version, sha); err != nil {
		return res, err
	}
	a, err := u.Link.FetchLink(ctx, version)
	if err != nil {
		return res, fail("download_failed", err)
	}
	staged := false
	defer func() {
		if !staged {
			u.Link.Cleanup(a.Path)
		}
	}()
	if err := checkHeaders(a, version, sha); err != nil {
		return res, err
	}
	got, err := u.Link.SHA256(a.Path)
	if err != nil {
		return res, fail("download_failed", fmt.Errorf("hash binary: %w", err))
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(got)), []byte(sha)) != 1 {
		return res, fail("sha256_mismatch", errors.New("synus-link sha256 does not match the announced sha256"))
	}
	if err := u.Link.Stage(a.Path); err != nil {
		return res, fail("stage_failed", err)
	}
	staged = true
	res.Finish = func() error {
		if err := u.Link.RequestSwap(version, sha); err != nil {
			if u.State != nil {
				_ = u.State.SetFailed(ComponentLink, version)
			}
			return fail("swap_request_failed", err)
		}
		return nil
	}
	u.log().Info("synus-link update verified; handing over to the swap helper", "version", version, "previous", cur)
	return res, nil
}
