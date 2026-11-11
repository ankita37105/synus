// Package spool is the hand-off between synus-link (system user synus-link) and
// the agent's own account (user synus).
//
// synus-link must never write into the agent home itself: it runs as a different
// user, and the agent home is owned by (and fully controlled by) the agent. Instead
// link drops a job file into the spool; a root-defined systemd path unit starts
// `synus-link apply` as user synus, which performs the job inside the agent home
// with the agent's own permissions and writes a result file back.
//
// Layout (installer: /var/spool/synus, synus-link:synus 2770):
//
//	jobs/<seq>-<id>.json     written by link (0640), removed by apply
//	results/<id>.json        written by apply (0640), removed by link
//	blobs/<name>             verified bundles handed to apply (0640)
//	tmp/                     staging for atomic renames
package spool

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/synus/link/internal/vault"
)

// Operations.
const (
	OpPutModel      = "put_model"
	OpPutEnv        = "put_env"
	OpDeleteSecret  = "delete_secret"
	OpWipeAll       = "wipe_all"
	OpApplyConfig   = "apply_config"
	OpExtract       = "extract"
	OpInstall       = "install"
	OpActivate      = "activate"
	OpRemoveVersion = "remove_version"
	OpEnsureProject = "ensure_project"
)

// Job is one unit of work for the apply side.
type Job struct {
	ID       string           `json:"id"`
	Op       string           `json:"op"`
	SecretID string           `json:"secret_id,omitempty"`
	Label    string           `json:"label,omitempty"`
	Model    *vault.ModelMeta `json:"model,omitempty"`
	APIKey   string           `json:"api_key,omitempty"`
	EnvMeta  *vault.EnvMeta   `json:"env_meta,omitempty"`
	Creds    *vault.EnvCreds  `json:"creds,omitempty"`
	Config   json.RawMessage  `json:"config,omitempty"`
	Version  string           `json:"version,omitempty"`
	Blob     string           `json:"blob,omitempty"`
	SHA256   string           `json:"sha256,omitempty"`
	Slug     string           `json:"slug,omitempty"`
}

// Result is the apply side's answer.
type Result struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

const (
	maxJobBytes    = 4 << 20
	maxResultBytes = 64 << 10
	fileMode       = 0o640
)

var (
	idRe      = regexp.MustCompile(`^[0-9a-f]{32}$`)
	jobNameRe = regexp.MustCompile(`^([0-9]{20})-([0-9a-f]{32})\.json$`)
	// BlobNameRe restricts blob file names.
	BlobNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// Dirs.
func jobsDir(d string) string    { return filepath.Join(d, "jobs") }
func resultsDir(d string) string { return filepath.Join(d, "results") }
func tmpDir(d string) string     { return filepath.Join(d, "tmp") }

// BlobsDir is where verified bundles are staged for the apply side.
func BlobsDir(d string) string { return filepath.Join(d, "blobs") }

// BlobPath returns the path of a blob after validating its name.
func BlobPath(d, name string) (string, error) {
	if !BlobNameRe.MatchString(name) || strings.Contains(name, "..") {
		return "", errors.New("invalid blob name")
	}
	return filepath.Join(BlobsDir(d), name), nil
}

// writeShared writes data to dir/name atomically with mode 0640 (set explicitly so a
// restrictive UMask does not hide the file from the other side), staging in tmp/.
func writeShared(spoolDir, dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(tmpDir(spoolDir), ".w-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(fileMode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		return err
	}
	ok = true
	return nil
}

// readRegular reads a regular file (never through a symlink) up to limit bytes.
func readRegular(path string, limit int64) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if fi.Size() > limit {
		return nil, errors.New("file too large")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ErrTimeout means no result arrived in time (is the synus-apply path unit running?).
var ErrTimeout = errors.New("timed out waiting for the agent-side apply job")

// Client submits jobs (link side).
type Client struct {
	Dir  string
	Poll time.Duration // default 200ms
}

// Init creates the spool subdirectories (they normally exist from the installer).
func Init(dir string) error {
	for _, d := range []string{jobsDir(dir), resultsDir(dir), BlobsDir(dir), tmpDir(dir)} {
		if err := os.MkdirAll(d, 0o770); err != nil {
			return err
		}
	}
	return nil
}

// Do submits j and waits for its result. A failed job is returned as an error.
func (c *Client) Do(ctx context.Context, j Job, timeout time.Duration) error {
	j.ID = newID()
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%020d-%s.json", time.Now().UnixNano(), j.ID)
	if err := writeShared(c.Dir, jobsDir(c.Dir), name, data); err != nil {
		return fmt.Errorf("spool job: %w", err)
	}
	for i := range data {
		data[i] = 0
	}
	poll := c.Poll
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resPath := filepath.Join(resultsDir(c.Dir), j.ID+".json")
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		if b, err := readRegular(resPath, maxResultBytes); err == nil {
			_ = os.Remove(resPath)
			var r Result
			if err := json.Unmarshal(b, &r); err != nil || r.ID != j.ID {
				return errors.New("apply returned an invalid result")
			}
			if !r.OK {
				if r.Error == "" {
					r.Error = "apply job failed"
				}
				return errors.New(r.Error)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			// Withdraw the job if it was never picked up, so it does not run later.
			_ = os.Remove(filepath.Join(jobsDir(c.Dir), name))
			return ErrTimeout
		case <-t.C:
		}
	}
}

// Process drains the job queue (apply side), calling handle for each job in FIFO
// order and writing its result. Jobs are always removed, even when they fail, so a
// bad job cannot wedge the queue.
func Process(dir string, log *slog.Logger, handle func(Job) Result) error {
	if log == nil {
		log = slog.Default()
	}
	cleanStale(dir)
	for round := 0; round < 10000; round++ {
		ents, err := os.ReadDir(jobsDir(dir))
		if err != nil {
			return err
		}
		var names []string
		for _, e := range ents {
			if jobNameRe.MatchString(e.Name()) {
				names = append(names, e.Name())
			} else if !e.IsDir() {
				_ = os.Remove(filepath.Join(jobsDir(dir), e.Name())) // junk
			}
		}
		if len(names) == 0 {
			return nil
		}
		sort.Strings(names)
		name := names[0]
		id := jobNameRe.FindStringSubmatch(name)[2]
		path := filepath.Join(jobsDir(dir), name)
		b, err := readRetry(path, maxJobBytes)
		_ = os.Remove(path)
		var res Result
		var j Job
		switch {
		case err != nil:
			res = Result{Error: "could not read job: " + err.Error()}
		case json.Unmarshal(b, &j) != nil || j.ID != id || !idRe.MatchString(j.ID):
			res = Result{Error: "malformed job"}
		default:
			res = handle(j)
			log.Info("apply job done", "op", j.Op, "ok", res.OK)
		}
		for i := range b {
			b[i] = 0
		}
		res.ID = id
		out, _ := json.Marshal(res)
		if err := writeShared(dir, resultsDir(dir), id+".json", out); err != nil {
			log.Error("could not write apply result", "error", err)
		}
	}
	return errors.New("apply: too many jobs in one run")
}

// readRetry is readRegular with a short retry for transient errors (on Windows a file
// that was just renamed into place can be briefly locked by scanners).
func readRetry(path string, limit int64) ([]byte, error) {
	var err error
	for i := 0; i < 20; i++ {
		var b []byte
		if b, err = readRegular(path, limit); err == nil || errors.Is(err, os.ErrNotExist) {
			return b, err
		}
		if fi, lerr := os.Lstat(path); lerr == nil && !fi.Mode().IsRegular() {
			return nil, err // a symlink or directory never becomes valid
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, err
}

// cleanStale removes results nobody collected and leftover staging files (> 1 h old).
func cleanStale(dir string) {
	cutoff := time.Now().Add(-time.Hour)
	for _, d := range []string{resultsDir(dir), tmpDir(dir)} {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) && !fi.IsDir() {
				_ = os.Remove(filepath.Join(d, e.Name()))
			}
		}
	}
}
