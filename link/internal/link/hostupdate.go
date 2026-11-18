package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
)

// Host updates: after the hub redeploys, install.sh changes. The link only decides WHEN
// to ask; a root path unit (installed by install.sh) re-downloads and runs it.
//
//	ctl/host-update-request  {"sha256":"<hex>"}                (written here, 0600)
//	ctl/host-update-result   {"sha256","status","at","exit"}   (written by root)
const (
	hostUpdateMaxScript = 2 << 20
	hostUpdateEvery     = 6 * time.Hour
	hostUpdatePoll      = 15 * time.Second
	hostUpdateWait      = 50 * time.Minute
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
	NodeToken string
	HTTP      *http.Client
	CtlDir    string
	StateFile string
	// TasksRunning reports whether any task is running on this node.
	TasksRunning func() bool
	// Now is the clock (default time.Now).
	Now func() time.Time

	mu   sync.Mutex
	kick chan struct{}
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

func (u *HostUpdater) requestFile() string { return filepath.Join(u.CtlDir, "host-update-request") }
func (u *HostUpdater) resultFile() string  { return filepath.Join(u.CtlDir, "host-update-result") }

func (u *HostUpdater) kickCh() chan struct{} {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.kick == nil {
		u.kick = make(chan struct{}, 1)
	}
	return u.kick
}

// Kick asks for a check soon (call after every hub connect).
func (u *HostUpdater) Kick() {
	select {
	case u.kickCh() <- struct{}{}:
	default:
	}
}

// Run checks on Kick and every ~6 hours (jittered), polling the result every 15 s while an
// update is in flight. It returns when ctx ends.
func (u *HostUpdater) Run(ctx context.Context) {
	kick := u.kickCh()
	for {
		u.Step(ctx)
		wait := hostUpdateEvery + time.Duration(rand.Int63n(int64(hostUpdateEvery/10)))
		if st, _ := u.load(); st != nil && st.InFlight {
			wait = hostUpdatePoll
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-kick:
			t.Stop()
		case <-t.C:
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
	resp, err := hc.Do(req)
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

// Step runs one decision round. It never blocks on the update itself.
func (u *HostUpdater) Step(ctx context.Context) {
	if !strings.HasPrefix(strings.ToLower(u.HubURL), "https://") {
		u.log().Debug("host-update: skipped, hub url is not https")
		return
	}
	now := u.now()
	st, err := u.load()
	if err != nil && !os.IsNotExist(err) {
		u.log().Warn("host-update: state unreadable, starting a new baseline", "error", err)
	}
	if st != nil && st.InFlight {
		u.checkResult(st, now)
		return
	}
	sha, err := u.fetchSHA(ctx)
	if err != nil {
		u.log().Info("host-update: check failed", "error", err)
		return
	}
	if st == nil {
		u.save(&hostUpdateState{Applied: sha})
		u.log().Info("host-update: baseline recorded, no update triggered", "sha256", short(sha))
		return
	}
	switch {
	case sha == st.Applied:
		u.log().Info("host-update: up to date", "sha256", short(sha))
		return
	case sha == st.Refused:
		u.log().Debug("host-update: auto-update refused for this version", "sha256", short(sha))
		return
	case now.Unix() < st.NextAfter:
		u.log().Info("host-update: waiting for backoff", "sha256", short(sha), "tries", st.Tries,
			"retry_in_s", st.NextAfter-now.Unix())
		return
	}
	if u.TasksRunning != nil && u.TasksRunning() {
		u.log().Info("host-update: new version available, waiting for running tasks", "sha256", short(sha))
		return
	}
	if _, err := os.Stat(u.requestFile()); err == nil {
		u.log().Info("host-update: a request is already pending", "sha256", short(sha))
		return
	}
	_ = os.Remove(u.resultFile()) // a stale result must not be taken for this request
	b, _ := json.Marshal(map[string]string{"sha256": sha})
	if err := fsutil.WriteFileAtomic(u.requestFile(), b, 0o600); err != nil {
		u.log().Warn("host-update: cannot write request", "error", err)
		return
	}
	st.LastTry, st.InFlight, st.SentAt = sha, true, now.Unix()
	u.save(st)
	u.log().Info("host-update: requested", "sha256", short(sha))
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
