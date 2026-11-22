package link

// Bypass grants. The agent honours approval_mode:"off" / subagent_auto_approve on POST /v1/runs
// only when the body also carries bypass_grant:<token> and a grant file for that token exists,
// written by synus-link (not by the agent user, which cannot write the directory). A prompt-injected
// agent can call its own /v1/runs API, but it cannot mint a grant, so it cannot give itself Bypass.
//
// Contract (agent side: agent/gateway/platforms/api_server_runs.py):
//   - directory $SYNUS_BYPASS_GRANT_DIR (default /run/synus-link/grants), owned by the link user,
//     mode 0750, group = a group the agent is in (synus-spool) so the agent can read but not write;
//   - file name = hex sha256(token), token = 32 random bytes as hex (64 chars), sent only in the body;
//   - content {"session_key": "<X-Hermes-Session-Key of the run>", "expires_at": <unix s, now+120>};
//   - file owned by the link user, mode 0640, same group; written atomically (temp + rename);
//   - removed by the link as soon as the start call returns (started or failed), when the hub stops
//     the task, and swept on link start-up.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/synus/link/internal/hermes"
)

const (
	// BypassGrantDirEnv is the grant directory (both units read it).
	BypassGrantDirEnv = "SYNUS_BYPASS_GRANT_DIR"
	// BypassGrantGroupEnv names the group the agent reads grants through (default SYNUS_SOCK_GROUP).
	BypassGrantGroupEnv = "SYNUS_BYPASS_GRANT_GROUP"

	defaultBypassGrantDir = "/run/synus-link/grants"
	bypassGrantTTL        = 120 * time.Second
	// bypassQueueMax: a run that waited longer than this for a free slot starts without Bypass
	// (the user's choice may be stale by then; the link cannot ask the hub again).
	bypassQueueMax = 30 * time.Minute
)

var errNoGrantDir = errors.New("bypass grant directory is not available")

func bypassGrantDir() string {
	if d := strings.TrimSpace(os.Getenv(BypassGrantDirEnv)); d != "" {
		return filepath.Clean(d)
	}
	return defaultBypassGrantDir
}

// bypassGrantGID is the group grants are readable through (-1: leave the default group).
func bypassGrantGID() int {
	name := strings.TrimSpace(os.Getenv(BypassGrantGroupEnv))
	if name == "" {
		name = strings.TrimSpace(os.Getenv("SYNUS_SOCK_GROUP"))
	}
	if name == "" {
		return -1
	}
	g, err := user.LookupGroup(name)
	if err != nil {
		return -1
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return -1
	}
	return gid
}

// ensureBypassGrantDir creates the grant directory (only the last element: its parent, the
// link's RuntimeDirectory, must already exist) and makes sure it is a real directory this
// process owns, mode 0750, in the agent-readable group.
func ensureBypassGrantDir(dir string) error {
	if err := os.Mkdir(dir, 0o750); err != nil && !errors.Is(err, os.ErrExist) {
		return errNoGrantDir
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return errNoGrantDir
	}
	if !ownedByCurrentUser(fi) {
		return errors.New("bypass grant directory is not owned by synus-link")
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		return err
	}
	if gid := bypassGrantGID(); gid >= 0 {
		if err := chownPathGroup(dir, gid); err != nil {
			return err
		}
		// The parent (RuntimeDirectory /run/synus-link, 0750) must be traversable by the agent's
		// group too; the delegation socket setup normally does this already. Only a parent this
		// process owns is touched, and never its mode.
		if pfi, err := os.Lstat(filepath.Dir(dir)); err == nil && pfi.IsDir() && ownedByCurrentUser(pfi) {
			_ = chownPathGroup(filepath.Dir(dir), gid)
		}
	}
	return nil
}

// createBypassGrant writes a grant for one run start and returns the token and the file path.
func createBypassGrant(sessionKey string) (token, path string, err error) {
	if !hermes.ValidHeaderValue(sessionKey) {
		return "", "", errors.New("the run has no session key the agent can check a grant against")
	}
	dir := bypassGrantDir()
	if err := ensureBypassGrantDir(dir); err != nil {
		return "", "", err
	}
	token = randHex(32)
	sum := sha256.Sum256([]byte(token))
	path = filepath.Join(dir, hex.EncodeToString(sum[:]))
	body, _ := json.Marshal(map[string]any{"session_key": sessionKey, "expires_at": time.Now().Add(bypassGrantTTL).Unix()})
	tmp := filepath.Join(dir, ".tmp-"+randHex(8))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", "", err
	}
	_, err = f.Write(body)
	if err == nil {
		err = f.Chmod(0o640) // by fd: the link unit's UMask=0077 would drop the group bit
	}
	if err == nil {
		if gid := bypassGrantGID(); gid >= 0 {
			err = chownFileGroup(f, gid)
		}
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", "", err
	}
	return token, path, nil
}

// removeBypassGrant deletes a grant file (no-op for "").
func removeBypassGrant(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

// SweepBypassGrants removes every grant left behind (link start-up: no run start is in flight, so
// any grant there is stale). Only regular files are removed; a missing directory is fine.
func SweepBypassGrants() {
	dir := bypassGrantDir()
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.Type().IsRegular() {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// startAgentRun admits rr on the agent. A run that asked for Bypass gets a fresh grant for this
// one start call, unless it waited in the run queue for bypassQueueMax or longer, or the user has
// asked to stop it; without a grant the bypass fields are never sent (the run asks as usual).
// queuedSince is the zero time for a run that did not wait.
func (h *Handler) startAgentRun(ctx context.Context, t *taskState, rr hermes.RunRequest, queuedSince time.Time) (string, error) {
	rr.ApprovalMode, rr.SubagentAutoApprove, rr.BypassGrant = "", false, ""
	path := ""
	if t.bypass && !t.isStopping() {
		switch {
		case !queuedSince.IsZero() && time.Since(queuedSince) >= bypassQueueMax:
			h.Log.Warn("run waited too long for a free slot; starting it without Bypass", "task_id", t.taskID,
				"waited", time.Since(queuedSince).Round(time.Second).String())
		default:
			token, p, err := createBypassGrant(rr.SessionKey)
			if err != nil {
				h.Log.Warn("could not write a Bypass grant; starting the run without Bypass", "task_id", t.taskID, "error", err)
				break
			}
			path = p
			applyBypass(&rr, token)
			t.mu.Lock()
			t.grantPath = path
			t.mu.Unlock()
		}
	}
	runID, err := h.Agent.StartRun(ctx, rr)
	if path != "" {
		removeBypassGrant(path)
		t.mu.Lock()
		if t.grantPath == path {
			t.grantPath = ""
		}
		t.mu.Unlock()
	}
	return runID, err
}

// dropBypassGrant removes the task's grant, if a start call holds one right now (hub stop).
func (t *taskState) dropBypassGrant() {
	t.mu.Lock()
	p := t.grantPath
	t.grantPath = ""
	t.mu.Unlock()
	removeBypassGrant(p)
}
