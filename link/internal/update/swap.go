package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/synus/link/internal/fsutil"
)

// SwapResult is written by the root swap helper once a swap is finished
// ({"version":"<requested>","status":"ok"|"rolled_back"}).
type SwapResult struct {
	Version string `json:"version"`
	Status  string `json:"status"`
}

// SwapResultName is the helper's result file, next to link-ok in the link control dir.
const SwapResultName = "swap-link-result"

// SwapConfirmWait is how long, after the first hello of this process, the link watches for
// the swap helper's result (the helper writes it right after it saw link-ok).
var SwapConfirmWait = 3 * time.Minute

// swapPoll is the result-file check interval while waiting.
var swapPoll = time.Second

var swapReg struct {
	mu       sync.Mutex
	st       StateStore
	log      *slog.Logger
	watching bool
}

// ReconcileSwap runs at link startup. If the swap helper left a result, a rolled-back
// version is remembered as failed (so it is not retried until a different version is
// announced) and a successful one clears an older failure. The file is then removed.
//
// It also registers st so that WriteLinkOK can apply the result of a swap to THIS binary:
// the helper only reports "ok" after this process sent its hello and wrote link-ok, so the
// success is recorded only once a hello from the new binary confirmed it.
func ReconcileSwap(resultFile string, st StateStore, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	swapReg.mu.Lock()
	swapReg.st, swapReg.log = st, log
	swapReg.mu.Unlock()
	applySwapResult(resultFile, st, log)
}

// applySwapResult consumes resultFile; it reports whether a result was there.
func applySwapResult(resultFile string, st StateStore, log *slog.Logger) bool {
	fi, err := os.Lstat(resultFile)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return false
	}
	b, err := os.ReadFile(resultFile)
	if err != nil {
		return false
	}
	defer os.Remove(resultFile)
	var r SwapResult
	if json.Unmarshal(b, &r) != nil || !ValidVersion(r.Version) {
		log.Warn("ignoring unreadable swap result")
		return true
	}
	switch r.Status {
	case "rolled_back":
		log.Error("synus-link update did not become healthy and was rolled back", "version", r.Version)
		if st != nil {
			_ = st.SetFailed(ComponentLink, r.Version)
		}
	case "ok":
		log.Info("synus-link updated", "version", r.Version)
		if st != nil && st.Failed(ComponentLink) != "" {
			_ = st.SetFailed(ComponentLink, "")
		}
	}
	return true
}

// SelfSHA256 hashes the running executable. The link writes it to the link-ok file once it
// is connected to the hub; the swap helper compares it with the sha256 it installed, which
// proves that the new binary (not the old process) reconnected.
func SelfSHA256() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// WriteLinkOK records that this process is connected, i.e. its hello went out (see
// SelfSHA256). After the first call it watches the control dir for SwapConfirmWait: when a
// swap to this binary was pending, the helper answers with "ok" and the success is recorded
// right away instead of on the next start.
func WriteLinkOK(path string) error {
	sum, err := SelfSHA256()
	if err != nil {
		return errors.New("cannot hash own executable")
	}
	if err := fsutil.WriteFileAtomic(path, []byte(sum+"\n"), 0o600); err != nil {
		return err
	}
	watchSwapResult(filepath.Join(filepath.Dir(path), SwapResultName))
	return nil
}

func watchSwapResult(resultFile string) {
	swapReg.mu.Lock()
	if swapReg.watching || swapReg.st == nil {
		swapReg.mu.Unlock()
		return
	}
	swapReg.watching = true
	st, log := swapReg.st, swapReg.log
	swapReg.mu.Unlock()
	go func() {
		deadline := time.Now().Add(SwapConfirmWait)
		for time.Now().Before(deadline) {
			if applySwapResult(resultFile, st, log) {
				return
			}
			time.Sleep(swapPoll)
		}
	}()
}
