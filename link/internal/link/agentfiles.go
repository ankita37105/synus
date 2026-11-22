package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/hubapi"
)

// Helper steps and files (docs/autonomy-contract.md section 3): a step keeps the tool's arguments
// as its detail and the end preview as its result; files a helper writes show up live on the agent
// and, once it finishes, are uploaded to the hub so the panel can open them (file_id).

const (
	maxAgentLiveFiles   = 40        // written files added live per agent
	maxAgentUploadFiles = 40        // files uploaded per finished agent
	maxAgentUploadBytes = 25 << 20  // one uploaded helper file
	maxTaskUploadFiles  = 200       // helper files uploaded per task (all helpers)
	maxTaskUploadBytes  = 200 << 20 // helper bytes uploaded per task (all helpers)
	maxAgentTitle       = 200
	agentUploadWait     = 3 * time.Minute
)

// writeTools are the tools whose path argument names a file the helper wrote.
var writeTools = map[string]bool{"write_file": true, "create_file": true, "patch": true}

// V4A patch headers name every file a patch touches.
var patchFileRe = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update) File: (.+?)\s*$`)

// stepArgs is the tool call's arguments: an object, or an object encoded as a string.
func stepArgs(ev hermes.Event) map[string]any {
	switch v := ev.Fields["args"].(type) {
	case map[string]any:
		return v
	case string:
		m := map[string]any{}
		if json.Unmarshal([]byte(v), &m) == nil {
			return m
		}
	}
	return nil
}

// argsDetail is the arguments as compact JSON (<= 2 KB); "" without arguments.
func argsDetail(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return truncate(string(b), maxAgentStepBytes)
}

func argStr(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// oneLine is the first line of s, cut to n runes with an ellipsis.
func oneLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	if utf8.RuneCountInString(s) > n {
		s = strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
	}
	return s
}

func baseName(p string) string {
	p = strings.TrimRight(p, "/\\")
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func shortURL(s string) string {
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return oneLine(strings.TrimPrefix(u.Host, "www.")+strings.TrimRight(u.Path, "/"), 80)
	}
	return oneLine(s, 80)
}

// toolLabel turns "web_fetch" into "Web fetch".
func toolLabel(tool string) string {
	s := strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ", ".", " ").Replace(tool))
	if s == "" {
		return "Working"
	}
	r, n := utf8.DecodeRuneInString(s)
	return strings.ToUpper(string(r)) + s[n:]
}

// stepTitle is a short plain title for a tool call, built from its arguments (the preview only
// when the agent sent none).
func stepTitle(tool string, args map[string]any, preview string) string {
	label := toolLabel(tool)
	if len(args) == 0 {
		if p := oneLine(preview, 80); p != "" {
			return truncateRunes(label+": "+p, maxAgentTitle)
		}
		return label
	}
	var t string
	switch tool {
	case "write_file", "create_file":
		if p := argStr(args, "path", "file_path", "filename"); p != "" {
			t = "Write " + baseName(p)
		}
	case "patch":
		if p := firstPatchPath(args); p != "" {
			t = "Edit " + baseName(p)
		}
	case "read_file":
		if p := argStr(args, "path", "file_path"); p != "" {
			t = "Read " + baseName(p)
		}
	case "terminal", "shell", "bash":
		if c := argStr(args, "command", "cmd"); c != "" {
			t = "Run " + oneLine(c, 80)
		}
	case "execute_code":
		t = "Run code"
	case "web_search":
		if q := argStr(args, "query", "q"); q != "" {
			t = "Search: " + oneLine(q, 80)
		}
	case "web_extract", "web_fetch", "browser_navigate", "web_crawl":
		u := argStr(args, "url")
		if u == "" {
			if l := stringList(args["urls"]); len(l) > 0 {
				u = l[0]
			}
		}
		if u != "" {
			t = "Open " + shortURL(u)
		}
	case "search_files":
		if p := argStr(args, "pattern", "query"); p != "" {
			t = "Search files: " + oneLine(p, 80)
		}
	case "delegate_task":
		if g := argStr(args, "goal", "task"); g != "" {
			t = "Start helper: " + oneLine(g, 80)
		}
	}
	if t == "" {
		for _, k := range []string{"path", "query", "url", "command", "name", "text", "goal"} {
			if v := argStr(args, k); v != "" {
				t = label + ": " + oneLine(v, 80)
				break
			}
		}
	}
	if t == "" {
		t = label
	}
	return truncateRunes(t, maxAgentTitle)
}

func firstPatchPath(args map[string]any) string {
	if l := patchedPaths(args); len(l) > 0 {
		return l[0]
	}
	return ""
}

func patchedPaths(args map[string]any) []string {
	var out []string
	if p := argStr(args, "path", "file_path"); p != "" {
		out = append(out, p)
	}
	if body, ok := args["patch"].(string); ok {
		for _, m := range patchFileRe.FindAllStringSubmatch(body, 20) {
			out = append(out, strings.TrimSpace(m[1]))
		}
	}
	return out
}

// pathLike accepts a single-line path from a preview (no arguments sent).
func pathLike(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && len(s) <= 512 && !strings.ContainsAny(s, "\r\n\t\"'<>|*?") && !strings.Contains(s, " → ")
}

// writtenPaths is the files a write_file / create_file / patch call writes.
func writtenPaths(tool string, args map[string]any, preview string) []string {
	if !writeTools[tool] {
		return nil
	}
	var paths []string
	if len(args) > 0 {
		if tool == "patch" {
			paths = patchedPaths(args)
		} else if p := argStr(args, "path", "file_path", "filename"); p != "" {
			paths = []string{p}
		}
	} else if pathLike(preview) {
		paths = []string{strings.TrimSpace(preview)}
	}
	var out []string
	for _, p := range paths {
		if len(p) <= 1024 && !strings.ContainsRune(p, 0) {
			out = append(out, p)
		}
	}
	return out
}

// addLiveFiles adds written files to the agent (dedupe; at most maxAgentLiveFiles written ones).
func addLiveFiles(e *agentEntry, paths []string) {
	written := 0
	have := map[string]bool{}
	for _, f := range e.a.Files {
		if f.Action == "written" {
			written++
			have[f.Path] = true
		}
	}
	for _, p := range paths {
		if have[p] || written >= maxAgentLiveFiles {
			continue
		}
		have[p] = true
		written++
		e.a.Files = append(e.a.Files, agentFile{Path: p, Action: "written"})
	}
}

// mergeFiles is the completion's file list followed by files the book already had (live writes);
// a file_id already known is kept.
func mergeFiles(have, incoming []agentFile) []agentFile {
	ids := map[string]string{}
	for _, f := range have {
		if f.FileID != "" {
			ids[f.Action+"\x00"+f.Path] = f.FileID
		}
	}
	seen := map[string]bool{}
	var out []agentFile
	for _, l := range [][]agentFile{incoming, have} {
		for _, f := range l {
			k := f.Action + "\x00" + f.Path
			if seen[k] {
				continue
			}
			seen[k] = true
			if f.FileID == "" {
				f.FileID = ids[k]
			}
			out = append(out, f)
		}
	}
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

// agentHomeDir is the agent user's home (h.Home is the agent's own ~/.hermes-like home).
func (h *Handler) agentHomeDir() string {
	if h.Home != "" {
		return filepath.Dir(filepath.Clean(h.Home))
	}
	home, _ := os.UserHomeDir()
	return home
}

// realDir is d with symlinks resolved, absolute ("" when it does not exist).
func realDir(d string) string {
	if d = strings.TrimSpace(d); d == "" {
		return ""
	}
	real, err := filepath.EvalSymlinks(d)
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(real)
	if err != nil {
		return ""
	}
	return abs
}

// uploadScope is where one task's helper files may be uploaded from.
type uploadScope struct {
	roots    []string // allowed directories
	excluded []string // subtrees of a root that belong to other projects or tasks
	// notBefore, when set, refuses files last modified before it: a path taken from a helper's
	// tool call (not confirmed by its completion) is only uploaded if the helper changed it.
	notBefore time.Time
}

// uploadScopeFor is the run's own project directory when it has one. Without a project it is the
// agent's home minus the projects root, the other chats' folders and the shared inbox / outbox
// folders (other projects' files and other tasks' attachments are never pulled into this task);
// the run's own chat folder (~/synus/chats/<thread>/) is allowed.
func (h *Handler) uploadScopeFor(t *taskState) uploadScope {
	return h.uploadScopeAt(t.workDir, t.threadID)
}

// chatsRootFor is the folder holding one working folder per quick chat (runWorkFolder).
func chatsRootFor(home string) string { return filepath.Join(home, "synus", "chats") }

// uploadScopeAt is uploadScopeFor for a run whose project directory is workDir ("" = none) in
// thread ("" = unknown: no chat folder is allowed). It also runs on the apply side (export_files,
// as the agent user), where h only has Home.
func (h *Handler) uploadScopeAt(workDir, thread string) uploadScope {
	if workDir != "" {
		if r := realDir(workDir); r != "" {
			return uploadScope{roots: []string{r}}
		}
		return uploadScope{}
	}
	home := h.agentHomeDir()
	var sc uploadScope
	if r := realDir(home); r != "" {
		sc.roots = []string{r}
	}
	if chatDirRe.MatchString(thread) {
		// More specific than the excluded chats root, so allows() lets it through.
		if r := realDir(filepath.Join(chatsRootFor(home), thread)); r != "" {
			sc.roots = append(sc.roots, r)
		}
	}
	projects := strings.TrimSpace(os.Getenv(ProjectsDirEnv))
	if projects == "" {
		projects = filepath.Join(home, "synus", "projects")
	}
	for _, d := range []string{projects, chatsRootFor(home), filepath.Join(home, "synus", "inbox"), filepath.Join(home, "synus", "outbox"), os.Getenv(InboxEnv), os.Getenv("SYNUS_OUTBOX")} {
		if r := realDir(d); r != "" {
			sc.excluded = append(sc.excluded, r)
		}
	}
	if st := h.files(); st != nil {
		if r := realDir(filepath.Dir(st.outboxDir("x"))); r != "" {
			sc.excluded = append(sc.excluded, r)
		}
	}
	return sc
}

// within reports whether p is strictly inside dir; rel is the path below dir.
func within(dir, p string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

// allows reports whether the resolved path real may be uploaded: inside a root, not inside an
// excluded subtree (unless the root itself lies inside that subtree: the run's own chat folder
// below the excluded chats root), and no hidden file or folder below the root (~/.ssh, .env, the
// agent config).
func (sc uploadScope) allows(real string) bool {
	for _, r := range sc.roots {
		rel, ok := within(r, real)
		if !ok {
			continue
		}
		hidden := false
		for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
			hidden = hidden || strings.HasPrefix(part, ".")
		}
		if hidden {
			continue
		}
		blocked := false
		for _, x := range sc.excluded {
			if _, in := within(x, real); !in && x != real {
				continue
			}
			if _, rootInside := within(x, r); !rootInside {
				blocked = true
				break
			}
		}
		if !blocked {
			return true
		}
	}
	return false
}

// resolveAgentFile maps a path a helper wrote to a regular file the scope allows and opens it.
// A relative path resolves against workDir (the run's project directory) when set, else the home.
// The opened file is checked again (same file as the resolved path and, on Linux, the path the
// open descriptor really points at), so swapping a folder for a symlink after the check cannot
// make the link upload one of its own files. The caller closes the file.
func (h *Handler) resolveAgentFile(p, workDir string, sc uploadScope, max int64) (string, *os.File, error) {
	p = strings.TrimSpace(p)
	home := h.agentHomeDir()
	base := home
	if workDir != "" {
		base = workDir
	}
	switch {
	case p == "~":
		p = home
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		p = filepath.Join(home, p[2:])
	case !filepath.IsAbs(p):
		p = filepath.Join(base, p)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", nil, err
	}
	if real, err = filepath.Abs(real); err != nil {
		return "", nil, err
	}
	if !sc.allows(real) {
		return "", nil, errors.New("outside the run's folders")
	}
	fi, err := os.Lstat(real)
	if err != nil {
		return "", nil, err
	}
	if !fi.Mode().IsRegular() {
		return "", nil, errors.New("not a regular file")
	}
	if fi.Size() == 0 || fi.Size() > max {
		return "", nil, errors.New("empty or too large")
	}
	if !sc.notBefore.IsZero() && fi.ModTime().Before(sc.notBefore) {
		return "", nil, errUnchanged
	}
	// O_NOFOLLOW|O_NONBLOCK (unix): a symlink or FIFO swapped in after the Lstat can neither
	// redirect nor hang the open; the descriptor's own type is checked below.
	f, err := os.OpenFile(real, os.O_RDONLY|openReadFlags, 0)
	if err != nil {
		return "", nil, err
	}
	ofi, err := f.Stat()
	if err != nil || !ofi.Mode().IsRegular() || !os.SameFile(fi, ofi) {
		f.Close()
		return "", nil, errors.New("the file changed while it was checked")
	}
	if fdPath, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd())); err == nil && !sc.allows(fdPath) {
		f.Close()
		return "", nil, errors.New("outside the run's folders")
	}
	if ofi.Size() == 0 || ofi.Size() > max {
		f.Close()
		return "", nil, errors.New("empty or too large")
	}
	return real, f, nil
}

var errUnchanged = errors.New("not changed while the helper ran")

// skipNote collects why helper files were not uploaded, for one log line.
type skipNote []string

func (n *skipNote) add(path string, err error) {
	if len(*n) < 20 {
		*n = append(*n, baseName(path)+": "+err.Error())
	}
}

func (n skipNote) String() string { return strings.Join(n, "; ") }

// helperFile is one file a finished helper wrote, ready to be opened for upload.
type helperFile struct {
	path, real string
	open       func() (*os.File, error)
	done       func() // releases what the candidate holds (an exported copy); always called once
}

// helperFileCandidates resolves the files a helper reported. Installed servers (spool store) read
// them through an export_files job as the agent user (helperexport.go), because the link cannot
// read the agent home; development setups open them directly. done is idempotent: the caller
// releases each candidate after use and every candidate again (deferred) when it stops early.
func (h *Handler) helperFileCandidates(ctx context.Context, t *taskState, b *agentBook, agentID string, paths []string, max int64, since time.Time) []helperFile {
	var skipped skipNote
	defer func() {
		if len(skipped) > 0 {
			h.Log.Warn("helper files not uploaded", "task", t.taskID, "agent", agentID, "skipped", skipped.String())
		}
	}()
	if ex, ok := h.Store.(helperFileExporter); ok {
		b.mu.Lock()
		total := int64(maxTaskUploadBytes) - b.uploadBytes
		b.mu.Unlock()
		if total <= 0 {
			skipped.add("all", errors.New("the task's upload budget is used up"))
			return nil
		}
		var send []string
		for _, p := range paths {
			if len(p) <= maxExportPath {
				send = append(send, p)
			} else {
				skipped.add(p, errors.New("path too long"))
			}
		}
		a := exportArgs{Task: t.taskID, WorkDir: t.workDir, Paths: send, Max: max, Total: total}
		if a.WorkDir == "" && chatDirRe.MatchString(t.threadID) {
			a.Thread = t.threadID
		}
		if !since.IsZero() {
			a.Since = since.UnixMilli()
		}
		files, err := ex.ExportFiles(ctx, a)
		if err != nil {
			h.Log.Warn("helper files could not be read from the agent home", "task", t.taskID, "agent", agentID, "error", err)
			return nil
		}
		out := make([]helperFile, 0, len(files))
		for _, ef := range files {
			if ef.Blob == "" {
				skipped.add(ef.Path, errors.New(firstNonEmpty(ef.Skip, "skipped")))
				continue
			}
			name := ef.Blob
			real := ef.Real
			if real == "" {
				real = ef.Path
			}
			var once sync.Once
			out = append(out, helperFile{path: ef.Path, real: real,
				open: func() (*os.File, error) { return ex.OpenExported(name) },
				done: func() { once.Do(func() { ex.RemoveExported(name) }) }})
		}
		return out
	}
	sc := h.uploadScopeFor(t)
	sc.notBefore = since
	var out []helperFile
	for _, p := range paths {
		real, f, err := h.resolveAgentFile(p, t.workDir, sc, max)
		if err != nil {
			skipped.add(p, err)
			continue
		}
		f.Close()
		p := p
		out = append(out, helperFile{path: p, real: real,
			// re-resolved at open time so the descriptor checks run right before the upload
			open: func() (*os.File, error) { _, f, err := h.resolveAgentFile(p, t.workDir, sc, max); return f, err },
			done: func() {}})
	}
	return out
}

// takeUploadBudget reserves room for one helper file of size n in the task's total (b.mu not held).
func (b *agentBook) takeUploadBudget(n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.uploadFiles >= maxTaskUploadFiles || b.uploadBytes+n > maxTaskUploadBytes {
		return false
	}
	b.uploadFiles++
	b.uploadBytes += n
	return true
}

// giveUploadBudget returns a reservation whose upload failed.
func (b *agentBook) giveUploadBudget(n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.uploadFiles--
	b.uploadBytes -= n
}

// startAgentUploads uploads a finished agent's written files in the background (b.mu held).
// Files the agent itself reported as written when it finished (files_written) are sent; a tool
// call that names a path but failed or was denied never causes an upload. When the completion
// lists no written files at all (the agent's per-turn cleanup drops a helper's write log before
// subagent.complete reads it, so files_written arrives empty), the paths of its write_file /
// create_file / patch calls are used instead, but only files modified after the helper started:
// a failed write to an existing file leaves its old mtime and is not uploaded.
func (h *Handler) startAgentUploads(t *taskState, b *agentBook, e *agentEntry) {
	var reported, live []string
	for _, f := range e.a.Files {
		if f.Action != "written" || f.FileID != "" {
			continue
		}
		if e.reported[f.Path] {
			reported = append(reported, f.Path)
		} else {
			live = append(live, f.Path)
		}
	}
	if len(reported)+len(live) == 0 {
		return
	}
	skip := func(reason string) {
		h.Log.Warn("helper files not uploaded", "task", t.taskID, "agent", e.a.ID, "files", len(reported)+len(live), "reason", reason)
	}
	st := h.files()
	if st == nil {
		skip("file uploads are not configured on this link")
		return
	}
	paths, since := reported, time.Time{}
	if len(e.reported) == 0 {
		if e.a.StartedAt == nil {
			skip("the helper confirmed no written files and has no start time")
			return
		}
		paths = live
		since = time.UnixMilli(*e.a.StartedAt).Add(-2 * time.Second) // clock / mtime granularity slack
	} else if len(live) > 0 {
		h.Log.Info("helper files not uploaded: the helper did not confirm writing them", "task", t.taskID, "agent", e.a.ID, "files", len(live))
	}
	if len(paths) == 0 {
		return
	}
	if len(paths) > maxAgentUploadFiles {
		paths = paths[:maxAgentUploadFiles]
	}
	go h.uploadAgentFiles(st, t, b, e.a.ID, paths, since)
}

func (h *Handler) uploadAgentFiles(st *fileState, t *taskState, b *agentBook, agentID string, paths []string, since time.Time) {
	ctx, cancel := context.WithTimeout(h.base(), agentUploadWait)
	defer cancel()
	max := int64(maxAgentUploadBytes)
	if st.cfg.MaxUpload > 0 && st.cfg.MaxUpload < max {
		max = st.cfg.MaxUpload
	}
	ids := map[string]string{}
	sent := map[string]string{} // real path -> file id (two spellings of one file upload once)
	cands := h.helperFileCandidates(ctx, t, b, agentID, paths, max, since)
	defer func() {
		for _, c := range cands {
			c.done()
		}
	}()
	for _, c := range cands {
		p, real := c.path, c.real
		f, err := c.open()
		if err != nil {
			c.done()
			continue
		}
		if id, ok := sent[real]; ok {
			f.Close()
			c.done()
			ids[p] = id
			continue
		}
		size := int64(0)
		if fi, err := f.Stat(); err == nil {
			size = fi.Size()
		}
		if !b.takeUploadBudget(size) {
			f.Close()
			c.done()
			h.Log.Warn("helper file not uploaded: the task's upload budget is used up", "task", t.taskID, "agent", agentID)
			break
		}
		id, err := hubapi.UploadOpenFile(ctx, st.cfg.HTTP, st.cfg.HubURL, st.cfg.NodeToken, t.taskID, f, safeFileName(filepath.Base(real)), max)
		f.Close()
		c.done()
		if err != nil {
			b.giveUploadBudget(size)
			if ctx.Err() != nil {
				break
			}
			h.Log.Warn("helper file upload failed", "task", t.taskID, "agent", agentID, "file", filepath.Base(real), "error", err)
			continue
		}
		sent[real] = id
		ids[p] = id
		h.sendOrQueue(TypeEvent, map[string]any{
			"task_id": t.taskID, "kind": KindFile,
			"payload": map[string]any{"task_id": t.taskID, "file_id": id, "agent_id": agentID},
		})
	}
	if len(ids) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.agents[agentID]
	if e == nil {
		return
	}
	for i, f := range e.a.Files {
		if id, ok := ids[f.Path]; ok && f.Action == "written" && f.FileID == "" {
			e.a.Files[i].FileID = id
		}
	}
	files := append([]agentFile{}, e.a.Files...)
	// The agent has finished (and the book may be closed): send at once, not coalesced.
	h.sendOrQueue(TypeEvent, event(t, KindAgentUpdated, map[string]any{"agent_id": agentID, "patch": map[string]any{"files": files}}))
}
