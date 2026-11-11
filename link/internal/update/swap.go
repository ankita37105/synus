package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"

	"github.com/synus/link/internal/fsutil"
)

// SwapResult is written by the root swap helper once a swap is finished
// ({"version":"<requested>","status":"ok"|"rolled_back"}).
type SwapResult struct {
	Version string `json:"version"`
	Status  string `json:"status"`
}

// ReconcileSwap runs at link startup. If the swap helper left a result, a rolled-back
// version is remembered as failed (so it is not retried until a different version is
// announced) and a successful one clears an older failure. The file is then removed.
func ReconcileSwap(resultFile string, st StateStore, log *slog.Logger) {
	b, err := os.ReadFile(resultFile)
	if err != nil {
		return
	}
	defer os.Remove(resultFile)
	var r SwapResult
	if json.Unmarshal(b, &r) != nil || !ValidVersion(r.Version) {
		log.Warn("ignoring unreadable swap result")
		return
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

// WriteLinkOK records that this process is connected (see SelfSHA256).
func WriteLinkOK(path string) error {
	sum, err := SelfSHA256()
	if err != nil {
		return errors.New("cannot hash own executable")
	}
	return fsutil.WriteFileAtomic(path, []byte(sum+"\n"), 0o600)
}
