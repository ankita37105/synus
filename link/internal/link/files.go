package link

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/hubapi"
)

// Files on the node: run attachments are downloaded before a run starts, and
// files the agent puts in ~/synus/outbox/<task> (or sends with synus-send-file)
// are uploaded to POST /api/node/files and announced with a file event.

// FileConfig tells the handler how to reach the hub's node file API and where
// the agent's outbox lives. Set it once with Handler.SetFiles.
type FileConfig struct {
	HubURL    string
	NodeToken string
	HTTP      *http.Client
	// OutboxRoot holds one directory per task (default ~/synus/outbox).
	OutboxRoot string
	// MaxUpload and MaxDownload cap one file (defaults: the hub's caps).
	MaxUpload   int64
	MaxDownload int64
	// Poll is the outbox scan interval (default 1.5s).
	Poll time.Duration
}

type fileSig struct {
	size  int64
	mtime time.Time
}

type fileState struct {
	cfg   FileConfig
	mu    sync.Mutex         // serializes outbox scans (watcher and synus-send-file)
	seen  map[string]fileSig // last scan's signature, to wait for a file to stop changing
	done  map[string]fileSig // files already handled that could not be moved aside
	fixed map[string]bool    // task outboxes a fix_outbox job was already requested for
}

var fileStates sync.Map // *Handler -> *fileState

// SetFiles enables run attachments and the outbox for this handler.
func (h *Handler) SetFiles(c FileConfig) {
	if c.MaxUpload <= 0 {
		c.MaxUpload = hubapi.MaxUploadBytes
	}
	if c.MaxDownload <= 0 {
		c.MaxDownload = hubapi.MaxAttachmentBytes
	}
	if c.Poll <= 0 {
		c.Poll = 1500 * time.Millisecond
	}
	fileStates.Store(h, &fileState{cfg: c, seen: map[string]fileSig{}, done: map[string]fileSig{}, fixed: map[string]bool{}})
}

func (h *Handler) files() *fileState {
	if v, ok := fileStates.Load(h); ok {
		return v.(*fileState)
	}
	return nil
}

// fileCaps lists the capabilities built in this file (CapFiles).
func fileCaps() []string { return []string{CapFiles} }

// safeFileName reduces a user-supplied name to a plain file name.
func safeFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(strings.TrimLeft(name, ". "))
	if len(name) > 150 {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		name = name[:150-len(ext)] + ext
	}
	if name == "" {
		name = "attachment"
	}
	return name
}

func uniqueName(dir, name string) string {
	p := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		if _, err := os.Lstat(p); err != nil {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
}

// prepareAttachments downloads d.Attachments into dir and returns the local
// paths (for the run input). It returns the files that arrived even when some
// failed; the error then names the ones that did not (it never aborts the rest).
func (h *Handler) prepareAttachments(ctx context.Context, d RunData, dir string) ([]string, error) {
	if len(d.Attachments) == 0 {
		return nil, nil
	}
	st := h.files()
	if st == nil {
		return nil, errors.New("this server cannot receive attachments (file transfer is not configured)")
	}
	dirMode, fileMode := os.FileMode(0o755), os.FileMode(0o644)
	if root := strings.TrimSpace(os.Getenv(InboxEnv)); root != "" {
		// Shared inbox. The root (/var/lib/synus-inbox) is 2750 synus-link:synus: only the link and
		// the agent's group can enter it at all, so inside it the task dir and files are readable by
		// "other". Relying on group inheritance does not work here: a plain chmod clears the setgid
		// bit, and the link unit's RestrictSUIDSGID=true refuses to set it (EPERM), so the files kept
		// the link's own group and the agent could not read them (both seen on a real VPS).
		dirMode, fileMode = 0o755, 0o644
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("cannot create %s: %w", dir, err)
	}
	_ = os.Chmod(dir, dirMode)
	var paths []string
	var errs []error
	for _, a := range d.Attachments {
		label := safeFileName(a.Name)
		if a.FileID == "" {
			errs = append(errs, fmt.Errorf("attachment %q has no file id", label))
			continue
		}
		if a.Size > st.cfg.MaxDownload {
			errs = append(errs, fmt.Errorf("attachment %q is larger than %d MB", label, st.cfg.MaxDownload>>20))
			continue
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		tmp := filepath.Join(dir, fmt.Sprintf(".synus-dl-%s.partial", NewID()))
		err := hubapi.DownloadFile(dctx, st.cfg.HTTP, st.cfg.HubURL, st.cfg.NodeToken, a.FileID, tmp, st.cfg.MaxDownload)
		cancel()
		if err != nil {
			_ = os.Remove(tmp)
			errs = append(errs, fmt.Errorf("attachment %q: %w", label, err))
			continue
		}
		_ = os.Chmod(tmp, fileMode)
		dest := uniqueName(dir, label)
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.Remove(tmp)
			errs = append(errs, fmt.Errorf("attachment %q: %w", label, err))
			continue
		}
		paths = append(paths, dest)
	}
	return paths, errors.Join(errs...)
}

// outboxDir is the outbox directory of a task.
func (st *fileState) outboxDir(taskID string) string {
	root := st.cfg.OutboxRoot
	if root == "" {
		if u, err := os.UserHomeDir(); err == nil {
			root = filepath.Join(u, "synus", "outbox")
		} else {
			root = filepath.Join(os.TempDir(), "synus-outbox")
		}
	}
	return filepath.Join(root, taskID)
}

// watchOutbox uploads files the agent writes for taskID until ctx ends, then
// scans once more so files written just before the run ended are not lost.
func (h *Handler) watchOutbox(ctx context.Context, taskID string) {
	st := h.files()
	if st == nil || taskID == "" {
		return
	}
	t := time.NewTicker(st.cfg.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(h.base(), 2*time.Minute)
			_, _ = h.scanOutbox(sctx, st, taskID, true)
			cancel()
			return
		case <-t.C:
			_, _ = h.scanOutbox(ctx, st, taskID, false)
		}
	}
}

// OutboxDir implements delegate.FileBroker: where synus-send-file puts files.
func (h *Handler) OutboxDir(taskID string) (string, error) {
	st := h.files()
	if st == nil {
		return "", errors.New("file transfer is not configured on this server")
	}
	id, err := h.resolveTask(taskID)
	if err != nil {
		return "", err
	}
	return st.outboxDir(id), nil
}

// SendOutbox implements delegate.FileBroker: upload everything in the task's
// outbox now and return the names sent.
func (h *Handler) SendOutbox(ctx context.Context, taskID string) ([]string, error) {
	st := h.files()
	if st == nil {
		return nil, errors.New("file transfer is not configured on this server")
	}
	id, err := h.resolveTask(taskID)
	if err != nil {
		return nil, err
	}
	return h.scanOutbox(ctx, st, id, true)
}

const outboxSubdir = ".sent"

// scanOutbox uploads the regular files directly inside the task outbox. With
// final=false a file must be unchanged since the previous scan (the agent may
// still be writing it). Only regular files are read, never symlinks or
// directories, so the outbox cannot be used to read other files on the node.
func (h *Handler) scanOutbox(ctx context.Context, st *fileState, taskID string, final bool) ([]string, error) {
	dir := st.outboxDir(taskID)
	st.mu.Lock()
	defer st.mu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var sent []string
	var errs []error
	live := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || e.Type()&os.ModeType != 0 {
			continue
		}
		path := filepath.Join(dir, name)
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		sig := fileSig{fi.Size(), fi.ModTime()}
		live[path] = true
		if d, ok := st.done[path]; ok && d == sig {
			continue
		}
		if !final {
			if prev, ok := st.seen[path]; !ok || prev != sig || time.Since(sig.mtime) < time.Second {
				st.seen[path] = sig
				continue
			}
		}
		if sig.size == 0 {
			continue
		}
		fileID, err := hubapi.UploadFile(ctx, st.cfg.HTTP, st.cfg.HubURL, st.cfg.NodeToken, taskID, path, name, st.cfg.MaxUpload)
		if err != nil {
			if errors.Is(err, hubapi.ErrFileTooLarge) {
				h.Log.Warn("outbox file skipped: too large", "task", taskID, "file", name)
				errs = append(errs, fmt.Errorf("%s is larger than %d MB and was not sent", name, st.cfg.MaxUpload>>20))
				st.done[path] = sig // do not retry the same file
				continue
			}
			if ctx.Err() != nil {
				errs = append(errs, ctx.Err())
				break
			}
			h.Log.Warn("outbox upload failed", "task", taskID, "file", name, "error", err)
			if errors.Is(err, os.ErrPermission) {
				h.requestOutboxFix(st, taskID) // moved in with the agent's own group: re-copy it (outboxfix.go)
			}
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		h.sendOrQueue(TypeEvent, map[string]any{
			"task_id": taskID, "kind": KindFile,
			"payload": map[string]any{"task_id": taskID, "file_id": fileID},
		})
		sent = append(sent, name)
		delete(st.seen, path)
		if !moveAside(dir, name) {
			st.done[path] = sig
		}
	}
	for p := range st.seen {
		if !live[p] && filepath.Dir(p) == dir {
			delete(st.seen, p)
		}
	}
	for p := range st.done {
		if !live[p] && filepath.Dir(p) == dir {
			delete(st.done, p)
		}
	}
	sort.Strings(sent)
	return sent, errors.Join(errs...)
}

// moveAside moves an uploaded file into <outbox>/.sent so it is not sent again.
func moveAside(dir, name string) bool {
	sub := filepath.Join(dir, outboxSubdir)
	if err := os.MkdirAll(sub, 0o755); err != nil {
		return os.Remove(filepath.Join(dir, name)) == nil
	}
	if os.Rename(filepath.Join(dir, name), uniqueName(sub, name)) == nil {
		return true
	}
	return os.Remove(filepath.Join(dir, name)) == nil
}
