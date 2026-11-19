package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/synus/link/internal/hubapi"
	"hash/fnv"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/update"
)

// Host updates: after the hub redeploys, install.sh changes. The link only decides WHEN
// to ask; a root path unit (installed by install.sh) re-downloads and runs it.
//
//	ctl/host-update-request  {"sha256":"<hex>"}                (written here, 0600)
//	ctl/host-update-result   {"sha256","status","at","exit"}   (written by root)
//
// Hub gate (cap "host_update_gate"): a hub that knows this cap sends a host_update frame
// after every hello. {"allowed":false} means the hub decides when this server updates its
// installer (staged rollout, pins, the owner's auto-update setting, update slots): the link
// then never requests one on its own. {"allowed":true,"sha256":"<hex>"} is the hub handing
// this server an update slot: the link requests that exact script, waits for the result and
// acks it (codes below). The gate resets on every reconnect; a hub that never sends the
// frame (older hub) keeps the old behavior: the link checks by itself, about 6 hours apart
// and once per connect after a per-node delay of 1-31 minutes (so a fleet that reconnects
// together after a hub redeploy does not reinstall at the same moment).
const (
	hostUpdateMaxScript = 2 << 20
	hostUpdateEvery     = 6 * time.Hour
	hostUpdatePoll      = 15 * time.Second
	hostUpdateWait      = 50 * time.Minute
	// hostGrantWait bounds one hub-granted update (the hub's slot lasts 60 minutes).
	hostGrantWait = 55 * time.Minute
	// hostConnectGrace lets a gating hub speak before the per-connect check can run.
	hostConnectGrace  = time.Minute
	hostConnectSpread = 30 * time.Minute
)

// Host update frame, capability and ack codes (mirror engine-go/internal/updates/hostgate.go).
const (
	TypeHostUpdate    = "host_update"
	CapHostUpdateGate = "host_update_gate"

	CodeHostMismatch  = "host_update_mismatch"    // the hub serves another script than it granted
	CodeHostRefused   = "host_update_refused"     // auto-update is disabled on this server
	CodeHostFailed    = "host_update_failed"      // the installer run did not succeed
	CodeHostBackoff   = "host_update_backoff"     // a recent attempt failed; retried later
	CodeHostPending   = "host_update_pending"     // an earlier request has not finished yet
	CodeHostCheck     = "host_update_check"       // install.sh could not be fetched
	CodeHostNoInstall = "host_update_unavailable" // no https hub or no state dir
)

var hostUpdateBackoff = []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

type hostUpdateState struct {
	Applied   string `json:"applied"`
	LastTry   string `json:"last_try"`
	Tries     int    `json:"tries"`
	NextAfter int64  `json:"next_after"`
	InFlight  bool   `json:"in_flight,omitempty"`
	SentAt    int64  `json:"sent_at,omitempty"`
	Refused   string `json:"refused,omitempty"`
}

// HostUpdater applies installer updates automatically (see the contract above).
type HostUpdater struct {
	Log       *slog.Logger
	HubURL    string
	NodeID    string // seeds the per-node connect delay
	NodeToken string
	HTTP      *http.Client
	CtlDir    string
	StateFile string
	// TasksRunning reports whether any task is running on this node.
	TasksRunning func() bool
	// Now is the clock (default time.Now).
	Now func() time.Time
	// PollEvery overrides hostUpdatePoll while a granted update waits (tests).
	PollEvery time.Duration
	// SigningEnabled reports whether release signing is configured on this node (nil: the
	// release public keys of package update). install.sh is not covered by the signed
	// manifest and runs as root, so while signing is on installer updates are refused:
	// otherwise a compromised hub could bypass signing by serving its own install.sh.
	SigningEnabled func() bool

	mu      sync.Mutex
	kick    chan struct{}
	conn    chan struct{}
	gated   bool       // the hub gates host updates on this connection
	stepMu  sync.Mutex // one decision round (or result check) at a time
	grantMu sync.Mutex // one granted update at a time
}

func (u *HostUpdater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *HostUpdater) log() *slog.Logger {
	if u.Log != nil {
		return u.Log
	}
	return slog.Default()
}

func (u *HostUpdater) signingOn() bool {
	if u.SigningEnabled != nil {
		return u.SigningEnabled()
	}
	return (*update.ReleaseVerifier)(nil).Enabled()
}

func (u *HostUpdater) poll() time.Duration {
	if u.PollEvery > 0 {
		return u.PollEvery
	}
	return hostUpdatePoll
}

func (u *HostUpdater) requestFile() string { return filepath.Join(u.CtlDir, "host-update-request") }
func (u *HostUpdater) resultFile() string  { return filepath.Join(u.CtlDir, "host-update-result") }

func (u *HostUpdater) chans() (kick, conn chan struct{}) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.kick == nil {
		u.kick = make(chan struct{}, 1)
		u.conn = make(chan struct{}, 1)
	}
	return u.kick, u.conn
}

// Kick asks for a check now.
func (u *HostUpdater) Kick() {
	kick, _ := u.chans()
	select {
	case kick <- struct{}{}:
	default:
	}
}

// Connected is called after every hub connect: it clears the hub gate (the hub repeats
// it after the hello) and schedules a check ConnectDelay from now.
func (u *HostUpdater) Connected() {
	u.mu.Lock()
	u.gated = false
	u.mu.Unlock()
	_, conn := u.chans()
	select {
	case conn <- struct{}{}:
	default:
	}
}

// SetGated records that the hub decides when this server updates its installer.
func (u *HostUpdater) SetGated() {
	u.mu.Lock()
	u.gated = true
	u.mu.Unlock()
}

// Gated reports whether the hub gates host updates on the current connection.
func (u *HostUpdater) Gated() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.gated
}

// ConnectDelay is the wait between a connect and the next check: a 1 minute grace plus
// 0-30 minutes derived from the node id (stable per node, spread across a fleet).
func ConnectDelay(nodeID string) time.Duration {
	if nodeID == "" {
		return hostConnectGrace + time.Duration(rand.Int63n(int64(hostConnectSpread)))
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(nodeID))
	return hostConnectGrace + time.Duration(h.Sum64()%uint64(hostConnectSpread))
}

func (u *HostUpdater) every() time.Duration {
	return hostUpdateEvery + time.Duration(rand.Int63n(int64(hostUpdateEvery/10)))
}

// Run checks ConnectDelay after each connect, on Kick and every ~6 hours (jittered),
// polling the result every 15 s while an update is in flight. It returns when ctx ends.
func (u *HostUpdater) Run(ctx context.Context) {
	kick, conn := u.chans()
	next := time.Now().Add(u.every())
	if st, _ := u.load(); st != nil && st.InFlight {
		next = time.Now()
	}
	for {
		t := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-conn:
			t.Stop()
			// A flapping connection must not push the check out forever: keep the earlier time.
			if d := time.Now().Add(ConnectDelay(u.NodeID)); d.Before(next) {
				next = d
			}
			continue
		case <-kick:
			t.Stop()
		case <-t.C:
		}
		u.Step(ctx)
		next = time.Now().Add(u.every())
		if st, _ := u.load(); st != nil && st.InFlight {
			next = time.Now().Add(hostUpdatePoll)
		}
	}
}

func (u *HostUpdater) load() (*hostUpdateState, error) {
	b, err := os.ReadFile(u.StateFile)
	if err != nil {
		return nil, err
	}
	var st hostUpdateState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (u *HostUpdater) save(st *hostUpdateState) {
	b, _ := json.Marshal(st)
	if err := fsutil.WriteFileAtomic(u.StateFile, b, 0o600); err != nil {
		u.log().Warn("host-update: cannot save state", "error", err)
	}
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// AppliedSHA is the sha256 of the installer version this server runs ("" = unknown yet),
// for hello.host_sha. A finished in-flight update is taken into account first.
func (u *HostUpdater) AppliedSHA() string {
	u.stepMu.Lock()
	defer u.stepMu.Unlock()
	st, err := u.load()
	if err != nil || st == nil {
		return ""
	}
	if st.InFlight {
		u.checkResult(st, u.now())
	}
	if !sha256Hex.MatchString(st.Applied) {
		return ""
	}
	return st.Applied
}

// fetchSHA downloads <hub>/install.sh (2 MB cap) and returns its sha256.
func (u *HostUpdater) fetchSHA(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(u.HubURL, "/")+"/install.sh", nil)
	if err != nil {
		return "", err
	}
	if u.NodeToken != "" {
		req.Header.Set("Authorization", "Bearer "+u.NodeToken)
	}
	hc := u.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	// right after a hub redeploy the proxy answers 503 for a few seconds: retry transient failures
	var resp *http.Response
	for i := 0; ; i++ {
		resp, err = hc.Do(req)
		transient := err != nil || resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
		if !transient || i >= len(hubapi.DownloadRetryDelays) || ctx.Err() != nil {
			break
		}
		if resp != nil {
			resp.Body.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(hubapi.DownloadRetryDelays[i]):
		}
	}
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("hub returned %d", resp.StatusCode)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(resp.Body, hostUpdateMaxScript+1))
	if err != nil {
		return "", err
	}
	if n > hostUpdateMaxScript {
		return "", errors.New("install.sh is over the size cap")
	}
	if n == 0 {
		return "", errors.New("install.sh is empty")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Step runs one decision round. It never blocks on the update itself. While the hub gates
// host updates it only records the first baseline and checks an in-flight result.
func (u *HostUpdater) Step(ctx context.Context) {
	u.stepMu.Lock()
	defer u.stepMu.Unlock()
	u.decide(ctx, !u.Gated(), "")
}

// decide is one round. granted: a request may be written; want: the sha the hub granted
// ("" = any). It returns the fetched sha and "" (up to date, baseline, or requested: see
// requested) or an ack code. Callers hold stepMu.
func (u *HostUpdater) decide(ctx context.Context, granted bool, want string) (sha, code string, requested bool) {
	if !strings.HasPrefix(strings.ToLower(u.HubURL), "https://") {
		u.log().Debug("host-update: skipped, hub url is not https")
		return "", CodeHostNoInstall, false
	}
	if u.signingOn() {
		u.log().Warn("host-update: skipped, release signing is on and install.sh is not signed; re-run the installer by hand")
		return "", CodeHostNoInstall, false
	}
	now := u.now()
	st, err := u.load()
	if err != nil && !os.IsNotExist(err) {
		u.log().Warn("host-update: state unreadable, starting a new baseline", "error", err)
	}
	if st != nil && st.InFlight {
		u.checkResult(st, now)
		if st.InFlight {
			return st.LastTry, CodeHostPending, false
		}
		if !granted {
			return st.Applied, "", false
		}
	}
	sha, err = u.fetchSHA(ctx)
	if err != nil {
		u.log().Info("host-update: check failed", "error", err)
		return "", CodeHostCheck, false
	}
	if st == nil {
		u.save(&hostUpdateState{Applied: sha})
		u.log().Info("host-update: baseline recorded, no update triggered", "sha256", short(sha))
		return sha, "", false
	}
	switch {
	case sha == st.Applied:
		u.log().Info("host-update: up to date", "sha256", short(sha))
		return sha, "", false
	case want != "" && sha != want:
		u.log().Info("host-update: the hub serves another installer than it granted", "sha256", short(sha), "granted", short(want))
		return sha, CodeHostMismatch, false
	case sha == st.Refused:
		u.log().Debug("host-update: auto-update refused for this version", "sha256", short(sha))
		return sha, CodeHostRefused, false
	case sha == st.LastTry && now.Unix() < st.NextAfter:
		// the backoff belongs to the installer that failed; a newer one (a fix) is tried right away
		u.log().Info("host-update: waiting for backoff", "sha256", short(sha), "tries", st.Tries,
			"retry_in_s", st.NextAfter-now.Unix())
		return sha, CodeHostBackoff, false
	case !granted:
		u.log().Info("host-update: new version available, the hub schedules it", "sha256", short(sha))
		return sha, "", false
	}
	if u.TasksRunning != nil && u.TasksRunning() {
		u.log().Info("host-update: new version available, waiting for running tasks", "sha256", short(sha))
		return sha, CodeBusy, false
	}
	if _, err := os.Stat(u.requestFile()); err == nil {
		u.log().Info("host-update: a request is already pending", "sha256", short(sha))
		return sha, CodeHostPending, false
	}
	_ = os.Remove(u.resultFile()) // a stale result must not be taken for this request
	b, _ := json.Marshal(map[string]string{"sha256": sha})
	if err := fsutil.WriteFileAtomic(u.requestFile(), b, 0o600); err != nil {
		u.log().Warn("host-update: cannot write request", "error", err)
		return sha, CodeHostNoInstall, false
	}
	if sha != st.LastTry {
		st.Tries, st.NextAfter = 0, 0 // a new installer starts a fresh backoff ladder
	}
	st.LastTry, st.InFlight, st.SentAt = sha, true, now.Unix()
	u.save(st)
	u.log().Info("host-update: requested", "sha256", short(sha))
	return sha, "", true
}

// Grant runs one hub-granted update to want ("" = whatever the hub serves) and waits for
// its result. It returns the sha this server runs afterwards and "" (applied, or already
// current) or an ack code.
func (u *HostUpdater) Grant(ctx context.Context, want string) (applied, code string) {
	u.grantMu.Lock()
	defer u.grantMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, hostGrantWait)
	defer cancel()
	for {
		u.stepMu.Lock()
		sha, c, requested := u.decide(ctx, true, want)
		u.stepMu.Unlock()
		switch {
		case requested:
			return u.awaitResult(ctx, sha)
		case c == CodeHostPending:
			// An earlier request (perhaps from before a restart) is still running: wait for it,
			// then decide again. A request file the state does not know about is not waited on.
			if st, err := u.load(); err != nil || !st.InFlight {
				return u.AppliedSHA(), CodeHostPending
			}
			if !u.sleep(ctx) {
				return u.AppliedSHA(), CodeHostPending
			}
			continue
		case c != "":
			return u.AppliedSHA(), c
		}
		return sha, ""
	}
}

func (u *HostUpdater) sleep(ctx context.Context) bool {
	t := time.NewTimer(u.poll())
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// awaitResult polls the result of the request for sha.
func (u *HostUpdater) awaitResult(ctx context.Context, sha string) (string, string) {
	for {
		u.stepMu.Lock()
		st, err := u.load()
		if err == nil && st.InFlight {
			u.checkResult(st, u.now())
		}
		u.stepMu.Unlock()
		switch {
		case err != nil:
			return "", CodeHostFailed
		case st.InFlight && st.LastTry == sha:
			if !u.sleep(ctx) {
				return st.Applied, CodeHostPending
			}
			continue
		case st.Applied == sha:
			return sha, ""
		case st.Refused == sha:
			return st.Applied, CodeHostRefused
		}
		return st.Applied, CodeHostFailed
	}
}

func (u *HostUpdater) checkResult(st *hostUpdateState, now time.Time) {
	b, err := os.ReadFile(u.resultFile())
	if err != nil {
		if now.Unix()-st.SentAt > int64(hostUpdateWait/time.Second) {
			u.log().Warn("host-update: no result in time", "sha256", short(st.LastTry))
			u.fail(st, now)
		}
		return
	}
	var r struct {
		SHA256 string `json:"sha256"`
		Status string `json:"status"`
		Exit   int    `json:"exit"`
	}
	if json.Unmarshal(b, &r) != nil || r.SHA256 != st.LastTry || !sha256Hex.MatchString(r.SHA256) {
		return // stale or unreadable: keep waiting
	}
	_ = os.Remove(u.resultFile())
	switch r.Status {
	case "ok":
		st.Applied, st.Tries, st.NextAfter, st.InFlight = st.LastTry, 0, 0, false
		u.save(st)
		u.log().Info("host-update: applied", "sha256", short(st.LastTry))
	case "refused":
		st.Refused, st.InFlight = st.LastTry, false
		u.save(st)
		u.log().Info("host-update: auto-update is disabled on this server, not retrying this version", "sha256", short(st.LastTry))
	default: // failed, mismatch, anything else
		u.log().Info("host-update: attempt did not succeed", "sha256", short(st.LastTry), "status", r.Status, "exit", r.Exit)
		u.fail(st, now)
	}
}

func (u *HostUpdater) fail(st *hostUpdateState, now time.Time) {
	i := st.Tries
	if i >= len(hostUpdateBackoff) {
		i = len(hostUpdateBackoff) - 1
	}
	st.Tries++
	st.InFlight = false
	st.NextAfter = now.Add(hostUpdateBackoff[i]).Unix()
	u.save(st)
	u.log().Info("host-update: will retry later", "tries", st.Tries, "retry_in_s", int64(hostUpdateBackoff[i]/time.Second))
	_ = os.Remove(u.requestFile())
}

// TasksRunning reports whether any task is running on this node.
func (h *Handler) TasksRunning() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.tasks) > 0
}

// hostCaps announces the hub gate when a host updater is wired.
func (h *Handler) hostCaps() []string {
	if h.HostUpdate == nil {
		return nil
	}
	return []string{CapHostUpdateGate}
}

// hostHello adds hello.host_sha: the installer version this server runs ("" = unknown).
func (h *Handler) hostHello(d map[string]any) {
	if h.HostUpdate != nil {
		d["host_sha"] = h.HostUpdate.AppliedSHA()
	}
}

// handleHostUpdate is the hub's gate decision: hold (ack at once) or a granted update
// (acked when it finished; the ack may be lost when the installer restarts this link,
// the next hello's host_sha then tells the hub the outcome).
func (h *Handler) handleHostUpdate(f Frame) {
	u := h.HostUpdate
	if u == nil {
		h.ack(f, errors.New(CodeNotImplemented), map[string]any{"code": CodeNotImplemented})
		return
	}
	var d struct {
		Allowed bool   `json:"allowed"`
		SHA256  string `json:"sha256"`
		Reason  string `json:"reason"`
	}
	if json.Unmarshal(f.Data, &d) != nil || (d.SHA256 != "" && !sha256Hex.MatchString(d.SHA256)) {
		h.ack(f, errSecretPayload, map[string]any{"code": "payload_invalid"})
		return
	}
	u.SetGated()
	if !d.Allowed {
		h.Log.Debug("host-update: held by the hub", "reason", clipReason(d.Reason))
		h.ack(f, nil, map[string]any{"held": true})
		return
	}
	h.Log.Info("host-update: the hub granted an installer update", "sha256", short(d.SHA256))
	applied, code := u.Grant(h.base(), d.SHA256)
	extra := map[string]any{"sha256": applied}
	if code != "" {
		extra["code"] = code
		h.ack(f, errors.New(code), extra)
		return
	}
	h.ack(f, nil, extra)
}

func clipReason(s string) string {
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}
