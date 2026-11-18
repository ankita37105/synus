package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/synus/link/internal/spool"
)

// outboxTaskRe is the shape of a task id used as an outbox sub-directory.
var outboxTaskRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// FixOutboxGroup runs as the agent user (spool job fix_outbox). The task outbox is a setgid
// directory owned by the link's group, so a file the agent *creates* there is readable by the
// link. A file the agent *moves* in (mv, rename) keeps the agent's own group and mode, and the
// link gets "permission denied" (seen on a real VPS 2026-11-18). This re-creates each such
// file in place: copy to a hidden temp file in the same directory (it takes the directory's
// group), make it group-readable, and rename it over the original.
//
// Only regular files directly inside <root>/<task> are touched; symlinks and directories are
// skipped, so the job cannot be pointed at other files.
func FixOutboxGroup(root, task string) error {
	root = strings.TrimSpace(root)
	if root == "" || !filepath.IsAbs(root) {
		return errors.New("fix_outbox: SYNUS_OUTBOX is not set for the apply job")
	}
	if !outboxTaskRe.MatchString(task) {
		return errors.New("fix_outbox: invalid task id")
	}
	dir := filepath.Join(filepath.Clean(root), task)
	di, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !di.IsDir() {
		return errors.New("fix_outbox: task outbox is not a directory")
	}
	dirGID, ok := fileGID(di)
	if !ok {
		return nil // no ownership info on this platform: nothing to fix
	}
	if !ownedByCurrentUser(di) {
		return errors.New("fix_outbox: task outbox is not owned by the agent user")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || e.Type()&os.ModeType != 0 {
			continue
		}
		p := filepath.Join(dir, name)
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if gid, ok := fileGID(fi); ok && gid == dirGID && fi.Mode().Perm()&0o040 != 0 {
			continue // already readable by the link's group
		}
		if err := recopyInPlace(dir, name, fi); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func recopyInPlace(dir, name string, fi os.FileInfo) error {
	src := filepath.Join(dir, name)
	// O_NONBLOCK (unix) so a FIFO swapped in after the scan cannot hang the job.
	in, err := os.OpenFile(src, os.O_RDONLY|openReadFlags, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	ist, err := in.Stat()
	if err != nil {
		return err
	}
	if !ist.Mode().IsRegular() || !os.SameFile(fi, ist) {
		return nil // swapped since the scan: skip
	}
	tmp, err := os.CreateTemp(dir, ".fix-*.partial")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, in)
	if err == nil {
		// the apply unit runs with UMask=0077: set the mode explicitly (by fd, never by path) so
		// the link's group can read it
		err = tmp.Chmod(0o640)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), src)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// OutboxFixer is implemented by stores that can run a job as the agent user (SpoolStore).
type OutboxFixer interface {
	FixOutbox(ctx context.Context, taskID string) error
}

// FixOutbox implements OutboxFixer.
func (s *SpoolStore) FixOutbox(ctx context.Context, taskID string) error {
	args, _ := json.Marshal(map[string]string{"task": taskID})
	return s.Spool.Do(ctx, spool.Job{Op: spool.OpFixOutbox, Args: args}, 2*time.Minute)
}

// requestOutboxFix asks the agent side, once per task, to re-copy files the link cannot read.
// It runs in the background (st.mu is held by the scan); the next scan retries the upload.
// st.fixed is guarded by st.mu: requestOutboxFix must be called with st.mu held (it is, from
// scanOutbox).
func (h *Handler) requestOutboxFix(st *fileState, taskID string) {
	if st.fixed[taskID] {
		return
	}
	fx, ok := h.Store.(OutboxFixer)
	if !ok {
		return
	}
	st.fixed[taskID] = true
	go func() {
		ctx, cancel := context.WithTimeout(h.base(), 3*time.Minute)
		defer cancel()
		if err := fx.FixOutbox(ctx, taskID); err != nil {
			h.Log.Warn("could not fix outbox file permissions", "task", taskID, "error", err)
			st.mu.Lock()
			delete(st.fixed, taskID) // allow another attempt on a later scan
			st.mu.Unlock()
			return
		}
		h.Log.Info("outbox files re-copied so the link can read them", "task", taskID)
	}()
}
