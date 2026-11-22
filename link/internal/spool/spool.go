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
//	jobs/<seq>-<id>.json     written by link (0640); unclaimed jobs only
//	processing/<seq>-<id>.json  a job claimed by apply (atomic rename out of jobs/), removed when done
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
	// OpSweepTaskProviders removes per-task hub provider entries (tk_<task>) of tasks not in Args {keep:[task ids]}.
	OpSweepTaskProviders = "sweep_task_providers"
	// OpFixOutbox re-copies files the agent moved into its task outbox (Args {task}), so they take the
	// outbox's setgid group and the link can read them (a mv keeps the agent's own group).
	OpFixOutbox = "fix_outbox"
	// OpExportFiles copies files a helper wrote in the agent home (which synus-link cannot read:
	// ProtectHome) into blobs/helper-* for upload (Args {task, work_dir, paths, max, total};
	// Result.Data = [{path, real, blob, size}]). The link removes each blob after the upload.
	OpExportFiles = "export_files"
	// Agent admin (U12): config.yaml keys and platform bot tokens.
	OpAgentConfig   = "agent_config"   // Args {op:get|set, values}; Result.Data = reply
	OpPlatformToken = "platform_token" // Args {secret_id, env, value, remove?}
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
	// Args carries the payload of the agent admin ops (see above).
	Args json.RawMessage `json:"args,omitempty"`
}

// Result is the apply side's answer.
type Result struct {
	ID    string          `json:"id"`
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"` // reply of read ops (<= maxResultBytes)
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
	BlobNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`) // "+" because release versions look like v0.23.1-synus.2+<commit>
)

// Dirs.
func jobsDir(d string) string       { return filepath.Join(d, "jobs") }
func resultsDir(d string) string    { return filepath.Join(d, "results") }
func tmpDir(d string) string        { return filepath.Join(d, "tmp") }
func processingDir(d string) string { return filepath.Join(d, "processing") }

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

var (
	errNotRegular = errors.New("not a regular file")
	errTooLarge   = errors.New("file too large")
)

// readRegular reads a regular file (never through a symlink) up to limit bytes. It opens
// first (O_NOFOLLOW|O_NONBLOCK, so a FIFO swapped in by the agent user cannot hang the
// caller) and checks the type on the open descriptor, so there is no check-then-open race.
func readRegular(path string, limit int64) ([]byte, error) {
	f, err := openRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errNotRegular
	}
	if fi.Size() > limit {
		return nil, errTooLarge
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errTooLarge
	}
	return b, nil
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
	// ClaimGrace is how long Do keeps waiting for the result of a job that apply had
	// already claimed when the timeout hit (default 10s).
	ClaimGrace time.Duration
}

// Init creates the spool subdirectories (they normally exist from the installer).
func Init(dir string) error {
	for _, d := range []string{jobsDir(dir), processingDir(dir), resultsDir(dir), BlobsDir(dir), tmpDir(dir)} {
		if err := os.MkdirAll(d, 0o770); err != nil {
			return err
		}
	}
	return nil
}

// Do submits j and waits for its result. A failed job is returned as an error.
//
// On timeout or cancellation the job is withdrawn by renaming it out of jobs/. apply
// claims jobs with the same kind of rename, so exactly one side wins: if the withdraw
// succeeds the job never runs; if it fails with ENOENT apply already has it, and Do
// keeps waiting for the real result for ClaimGrace instead of reporting a failure for
// a job that may still take effect.
func (c *Client) Do(ctx context.Context, j Job, timeout time.Duration) error {
	_, err := c.DoResult(ctx, j, timeout)
	return err
}

// DoResult is Do for read ops: it also returns the result data of the apply side.
func (c *Client) DoResult(ctx context.Context, j Job, timeout time.Duration) (json.RawMessage, error) {
	j.ID = newID()
	data, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%020d-%s.json", time.Now().UnixNano(), j.ID)
	if err := writeShared(c.Dir, jobsDir(c.Dir), name, data); err != nil {
		return nil, fmt.Errorf("spool job: %w", err)
	}
	for i := range data {
		data[i] = 0
	}
	poll := c.Poll
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	grace := c.ClaimGrace
	if grace <= 0 {
		grace = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resPath := filepath.Join(resultsDir(c.Dir), j.ID+".json")
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		if done, res, err := collect(resPath, j.ID); done {
			return res, err
		}
		select {
		case <-ctx.Done():
			if c.withdraw(name) {
				return nil, ErrTimeout
			}
			// apply already claimed the job: wait a bit for its outcome.
			deadline := time.NewTimer(grace)
			defer deadline.Stop()
			for {
				if done, res, err := collect(resPath, j.ID); done {
					return res, err
				}
				select {
				case <-deadline.C:
					return nil, ErrTimeout
				case <-t.C:
				}
			}
		case <-t.C:
		}
	}
}

// withdraw takes an unclaimed job back. It reports true only if this call removed the
// job from jobs/ (so apply can never run it); false means apply claimed it first (or it
// is gone).
func (c *Client) withdraw(name string) bool {
	dst := filepath.Join(tmpDir(c.Dir), ".withdrawn-"+newID())
	if err := os.Rename(filepath.Join(jobsDir(c.Dir), name), dst); err != nil {
		return false
	}
	_ = os.Remove(dst)
	return true
}

// collect reads and removes the result for id, if present.
func collect(resPath, id string) (bool, json.RawMessage, error) {
	b, err := readRegular(resPath, maxResultBytes)
	if err != nil {
		return false, nil, nil
	}
	_ = os.Remove(resPath)
	var r Result
	if err := json.Unmarshal(b, &r); err != nil || r.ID != id {
		return true, nil, errors.New("apply returned an invalid result")
	}
	if !r.OK {
		if r.Error == "" {
			r.Error = "apply job failed"
		}
		return true, nil, errors.New(r.Error)
	}
	return true, r.Data, nil
}

// Process drains the job queue (apply side), calling handle for each job in FIFO
// order and writing its result. Each job is first claimed by renaming it into
// processing/ (atomic, so a job withdrawn by link is never run), and is always removed
// afterwards, even when it fails, so a bad job cannot wedge the queue.
func Process(dir string, log *slog.Logger, handle func(Job) Result) error {
	if log == nil {
		log = slog.Default()
	}
	cleanStale(dir)
	if err := os.MkdirAll(processingDir(dir), 0o770); err != nil {
		return err
	}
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
		path := filepath.Join(processingDir(dir), name)
		if err := os.Rename(filepath.Join(jobsDir(dir), name), path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // withdrawn by link (or already claimed) between listing and claim
			}
			if rerr := os.Remove(filepath.Join(jobsDir(dir), name)); rerr != nil {
				return fmt.Errorf("claim job: %w", err)
			}
			continue
		}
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
		if errors.Is(err, errNotRegular) || errors.Is(err, errTooLarge) {
			return nil, err // a symlink, FIFO or directory never becomes valid
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, err
}

// cleanStale removes results nobody collected, leftover staging files and claimed jobs
// whose apply run died (> 1 h old).
func cleanStale(dir string) {
	cutoff := time.Now().Add(-time.Hour)
	for _, d := range []string{resultsDir(dir), tmpDir(dir), processingDir(dir)} {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) && !fi.IsDir() {
				_ = os.Remove(filepath.Join(d, e.Name()))
			}
		}
	}
}
