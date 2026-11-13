package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/hubapi"
)

// Runner runs an external command; tests replace it.
type Runner func(ctx context.Context, dir string, env []string, name string, args ...string) error

// ProgressPrefix starts every line the agent install streams. It matches the installer's own
// prefix, so the SSH provisioner and /var/log/synus-install.log show them in one stream.
const ProgressPrefix = "[synus-install] agent: "

// HeartbeatEvery is how often a silent install step reports that it is still running. It
// keeps SSH sessions and the panel's progress view alive during a long `uv sync`.
var HeartbeatEvery = 30 * time.Second

const (
	maxProgressLine = 300 // longer output lines are cut
	errTailBytes    = 800 // command output kept for the error message
)

// userinfoRe matches credentials in URLs (an index URL such as https://user:token@host/ that
// uv may echo), so streamed output never carries them.
var userinfoRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/@\s]+@`)

func redactLine(s string) string { return userinfoRe.ReplaceAllString(s, "${1}***@") }

// progressWriter turns command output into prefixed, redacted, length-capped lines on out and
// keeps the last bytes for the error message. It is safe for concurrent stdout/stderr writes.
type progressWriter struct {
	mu      sync.Mutex
	out     io.Writer
	buf     []byte
	tail    []byte
	lastOut time.Time
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tail = append(p.tail, b...)
	if len(p.tail) > errTailBytes {
		p.tail = append([]byte(nil), p.tail[len(p.tail)-errTailBytes:]...)
	}
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexAny(p.buf, "\r\n")
		if i < 0 {
			break
		}
		p.emit(string(p.buf[:i]))
		p.buf = p.buf[i+1:]
	}
	if len(p.buf) > 4096 { // a progress bar without newlines
		p.emit(string(p.buf))
		p.buf = p.buf[:0]
	}
	return len(b), nil
}

func (p *progressWriter) emit(line string) {
	line = strings.TrimSpace(line)
	if line == "" || p.out == nil {
		return
	}
	line = redactLine(line)
	if len(line) > maxProgressLine {
		line = line[:maxProgressLine] + "..."
	}
	p.lastOut = time.Now()
	_, _ = fmt.Fprintln(p.out, ProgressPrefix+line)
}

func (p *progressWriter) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.buf) > 0 {
		p.emit(string(p.buf))
		p.buf = nil
	}
}

func (p *progressWriter) heartbeat(step string, started time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.out == nil || time.Since(p.lastOut) < HeartbeatEvery/2 {
		return
	}
	p.lastOut = time.Now()
	_, _ = fmt.Fprintf(p.out, "%sstill working: %s (%s)\n", ProgressPrefix, step, time.Since(started).Round(time.Second))
}

func (p *progressWriter) errTail() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return redactLine(strings.TrimSpace(string(p.tail)))
}

func stepLabel(name string, args []string) string {
	l := strings.TrimSuffix(filepath.Base(name), ".exe")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		a := args[0]
		if name == "bash" || strings.HasSuffix(l, "sh") {
			a = filepath.Base(a)
		}
		l += " " + a
	}
	return l
}

// StreamRunner runs commands with their output streamed line by line to out (prefixed with
// ProgressPrefix, credentials in URLs redacted) and a heartbeat while a step is silent. The
// returned error carries the redacted output tail.
func StreamRunner(out io.Writer) Runner {
	return func(ctx context.Context, dir string, env []string, name string, args ...string) error {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		cmd.WaitDelay = 10 * time.Second
		pw := &progressWriter{out: out, lastOut: time.Now()}
		cmd.Stdout, cmd.Stderr = pw, pw
		step, started := stepLabel(name, args), time.Now()
		done := make(chan struct{})
		go func() {
			t := time.NewTicker(HeartbeatEvery)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					pw.heartbeat(step, started)
				}
			}
		}()
		err := cmd.Run()
		close(done)
		pw.flush()
		if err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("%w (%v)", err, ctx.Err())
			}
			return fmt.Errorf("%s: %w: %s", step, err, pw.errTail())
		}
		return nil
	}
}

// OSEnv is the in-process host implementation of Env. On installed nodes it runs
// inside `synus-link apply` as the agent user; in development it is used directly.
type OSEnv struct {
	Home      string // $SYNUS_HOME
	HubURL    string
	NodeToken string
	HTTP      *http.Client
	TmpDir    string // download dir (default $SYNUS_HOME/tmp)
	Agent     *hermes.Client
	Services  *Services
	Run       Runner // defaults to StreamRunner(Progress)
	// Progress receives the streamed install output and heartbeats (default os.Stderr: the
	// installer's terminal for install-bundle, the journal for synus-apply).
	Progress io.Writer
}

func (o *OSEnv) progress() io.Writer {
	if o.Progress != nil {
		return o.Progress
	}
	return os.Stderr
}

func (o *OSEnv) say(format string, a ...any) {
	_, _ = fmt.Fprintf(o.progress(), ProgressPrefix+format+"\n", a...)
}

func (o *OSEnv) runner() Runner {
	if o.Run != nil {
		return o.Run
	}
	return StreamRunner(o.progress())
}

func (o *OSEnv) versionsDir() string        { return filepath.Join(o.Home, "versions") }
func (o *OSEnv) versionDir(v string) string { return filepath.Join(o.versionsDir(), v) }
func (o *OSEnv) currentLink() string        { return filepath.Join(o.Home, "current") }

// CurrentVersion reads the `current` symlink.
func (o *OSEnv) CurrentVersion() (string, error) {
	t, err := os.Readlink(o.currentLink())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return filepath.Base(filepath.Clean(t)), nil
}

// Fetch downloads the bundle into TmpDir.
func (o *OSEnv) Fetch(ctx context.Context, version string) (*hubapi.Artifact, error) {
	return fetchBundle(ctx, o.HTTP, o.HubURL, o.NodeToken, o.tmpDir(), version)
}

func (o *OSEnv) tmpDir() string {
	if o.TmpDir != "" {
		return o.TmpDir
	}
	return filepath.Join(o.Home, "tmp")
}

func fetchBundle(ctx context.Context, hc *http.Client, hubURL, token, dir, version string) (*hubapi.Artifact, error) {
	if !ValidVersion(version) {
		return nil, errors.New("invalid version")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dest := filepath.Join(dir, "bundle-"+version+".tar.gz")
	a, err := hubapi.Download(ctx, hc, hubapi.BundleURL(hubURL, version), token, dest, hubapi.MaxBundleBytes)
	if err != nil {
		_ = os.Remove(dest)
		return nil, err
	}
	return a, nil
}

// SHA256 hashes a file.
func (o *OSEnv) SHA256(path string) (string, error) { return FileSHA256(path) }

// FileSHA256 returns the lowercase hex sha256 of a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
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

// Cleanup deletes the downloaded bundle.
func (o *OSEnv) Cleanup(path string) { _ = os.Remove(path) }

// Extract re-checks the sha256, then unpacks into versions/<v>, flattening a single
// wrapping directory. All file operations go through an os.Root on versions/.
func (o *OSEnv) Extract(_ context.Context, tarball, version, wantSHA string) error {
	if !ValidVersion(version) {
		return errors.New("invalid version")
	}
	got, err := FileSHA256(tarball)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(strings.ToLower(wantSHA))) != 1 {
		return errors.New("bundle sha256 mismatch")
	}
	// Never unpack over the live install: versions/<current> holds the running agent's code
	// and venv. The same version is the same content (versions are content hashes).
	if cur, _ := o.CurrentVersion(); cur == version {
		if fi, err := os.Lstat(o.versionDir(version)); err == nil && fi.IsDir() {
			if have := o.readMarker(version, bundleSHAMarker); have != "" && !strings.EqualFold(have, got) {
				return fmt.Errorf("version %s is active with different content; refusing to replace the live install", version)
			}
			o.say("version %s is already unpacked and active; keeping the live install", version)
			return nil
		}
	}
	if err := os.MkdirAll(o.versionsDir(), 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(o.versionsDir())
	if err != nil {
		return err
	}
	defer root.Close()
	staging := version + ".partial"
	if err := root.RemoveAll(staging); err != nil {
		return err
	}
	if err := root.Mkdir(staging, 0o755); err != nil {
		return err
	}
	f, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := ExtractTarGz(f, filepath.Join(o.versionsDir(), staging)); err != nil {
		_ = root.RemoveAll(staging)
		return err
	}
	src := staging
	if ents, err := os.ReadDir(filepath.Join(o.versionsDir(), staging)); err == nil && len(ents) == 1 && ents[0].IsDir() {
		src = staging + "/" + ents[0].Name()
	}
	if err := root.RemoveAll(version); err != nil {
		return err
	}
	if err := root.Rename(src, version); err != nil {
		_ = root.RemoveAll(staging)
		return err
	}
	_ = root.RemoveAll(staging)
	return o.writeMarker(version, bundleSHAMarker, got)
}

// Marker files inside versions/<v> (not part of any bundle).
const (
	bundleSHAMarker = ".synus-bundle-sha256" // sha256 of the tarball it was unpacked from
	installedMarker = ".synus-installed"     // written when Install finished successfully
)

func (o *OSEnv) writeMarker(version, name, value string) error {
	return os.WriteFile(filepath.Join(o.versionDir(version), name), []byte(value+"\n"), 0o644)
}

func (o *OSEnv) readMarker(version, name string) string {
	p := filepath.Join(o.versionDir(version), name)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 256 {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// installedOK reports whether versions/<v> holds a finished install: the marker, or (installs
// made before the marker existed) the venv entry point, or an overlay-only bundle.
func (o *OSEnv) installedOK(version string) bool {
	if fi, err := os.Lstat(filepath.Join(o.versionDir(version), installedMarker)); err == nil && fi.Mode().IsRegular() {
		return true
	}
	if _, err := os.Stat(filepath.Join(o.versionDir(version), "pyproject.toml")); err != nil {
		return false // overlay-only bundles have nothing to verify; run their hook again
	}
	_, err := os.Stat(filepath.Join(o.VenvDir(version), "bin", "synus"))
	return err == nil
}

// AgentPython is the CPython minor the Synus Agent needs. Every core dependency in the
// agent's pyproject.toml is gated `python_version >= '3.14'` and uv.lock only resolves for
// 3.14, so 3.12/3.13 would "install" almost nothing (scripts/synus/REQUIREMENTS.md).
const AgentPython = "3.14"

// VenvDir is the per-version virtualenv. It lives inside versions/<v>, so `current`
// switches the interpreter together with the code and a rollback keeps the old venv intact.
func (o *OSEnv) VenvDir(version string) string {
	return filepath.Join(o.versionDir(version), ".venv")
}

// PythonDir is where uv keeps its managed CPython builds (under the agent home, shared by all versions).
func (o *OSEnv) PythonDir() string { return filepath.Join(o.Home, "python") }

// AgentExtras are the optional dependency groups of agent/pyproject.toml every node installs:
//
//	messaging  aiohttp (the API server itself) and the chat-platform gateways
//	mcp        the MCP client, so hub connectors work on the node
//	anthropic  the native Anthropic provider (hub LLM proxy and BYOK Anthropic keys)
//	documents  docx/xlsx/pptx/pdf authoring for the document skills
var AgentExtras = []string{"messaging", "mcp", "anthropic", "documents"}

// UVSyncArgs is the `uv sync` command line (after "uv") Install runs.
func UVSyncArgs() []string {
	args := []string{"sync", "--locked", "--no-dev", "--python", AgentPython}
	for _, e := range AgentExtras {
		args = append(args, "--extra", e)
	}
	return args
}

// Timeouts of one agent install, innermost first. Every outer bound leaves room for the inner
// ones, so the step that actually hangs is the one that reports:
//
//	InstallTimeout        preflight + uv python + uv sync + overlay + smoke test (OSEnv.Install)
//	SpoolInstallTimeout   link waiting for that apply job (it may queue behind a running job)
//	AgentUpdateBudget     a whole agent update on the node: download, extract, install,
//	                      restart, health and a possible rollback. The hub's update request
//	                      timeout and the SSH provisioner's install job must be at least this.
const (
	InstallTimeout      = 30 * time.Minute
	SpoolExtractTimeout = 10 * time.Minute
	SpoolInstallTimeout = InstallTimeout + 5*time.Minute
	AgentUpdateBudget   = 5*time.Minute + SpoolExtractTimeout + SpoolInstallTimeout + 10*time.Minute
)

// Install follows scripts/synus/REQUIREMENTS.md of the bundle:
//
//  1. scripts/synus/preflight.sh --json (a failing host check aborts the install)
//  2. uv python install --no-bin --no-registry 3.14
//  3. UV_PROJECT_ENVIRONMENT=<versions/v/.venv> uv sync --locked --no-dev --python 3.14 --extra <AgentExtras...>
//  4. scripts/synus/install_overlay.sh with SYNUS_PYTHON=<venv python>
//  5. smoke test: <venv>/bin/synus --version
//
// Bundles without a pyproject.toml (overlay-only test bundles) skip steps 2, 3 and 5.
// Output is streamed (see StreamRunner). The active version is never re-installed: its
// venv is in use by the running agent.
func (o *OSEnv) Install(ctx context.Context, version string) error {
	if !ValidVersion(version) {
		return errors.New("invalid version")
	}
	dir := o.versionDir(version)
	if cur, _ := o.CurrentVersion(); cur == version && o.installedOK(version) {
		o.say("version %s is already installed and active; nothing to do", version)
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, InstallTimeout)
	defer cancel()
	venv := o.VenvDir(version)
	venvPy := filepath.Join(venv, "bin", "python")
	env := []string{
		"SYNUS_HOME=" + o.Home, "SYNUS_VERSION_DIR=" + dir, "SYNUS_VERSION=" + version,
		// uv: managed interpreter only (never the distro's python3), one venv per bundle version.
		"UV_PROJECT_ENVIRONMENT=" + venv,
		"UV_PYTHON_INSTALL_DIR=" + o.PythonDir(),
		"UV_PYTHON_PREFERENCE=only-managed",
		"UV_PYTHON_DOWNLOADS=manual",
	}
	run := o.runner()

	preflight := filepath.Join(dir, "scripts", "synus", "preflight.sh")
	if fi, err := os.Lstat(preflight); err == nil && fi.Mode().IsRegular() {
		o.say("checking this server (preflight)")
		if err := run(ctx, dir, env, "bash", preflight, "--json", "--install-dir", o.Home); err != nil {
			return fmt.Errorf("host preflight failed (this server cannot run the Synus Agent; see scripts/synus/REQUIREMENTS.md): %w", err)
		}
	}

	hasProject := false
	if _, err := os.Stat(filepath.Join(dir, "pyproject.toml")); err == nil {
		hasProject = true
		if _, err := os.Stat(filepath.Join(dir, "uv.lock")); err != nil {
			return errors.New("bundle has a pyproject.toml but no uv.lock; refusing an unpinned install")
		}
		uv, lerr := exec.LookPath("uv")
		if lerr != nil && o.Run == nil {
			return fmt.Errorf("uv is not installed: %w", lerr)
		}
		if uv == "" {
			uv = "uv"
		}
		if err := os.MkdirAll(o.PythonDir(), 0o700); err != nil {
			return err
		}
		o.say("installing Python %s", AgentPython)
		if err := run(ctx, dir, env, uv, "python", "install", "--no-bin", "--no-registry", AgentPython); err != nil {
			return err
		}
		o.say("installing the agent's dependencies (this can take several minutes on a small server)")
		if err := run(ctx, dir, env, uv, UVSyncArgs()...); err != nil {
			return err
		}
	}

	hook := filepath.Join(dir, "scripts", "synus", "install_overlay.sh")
	if fi, err := os.Lstat(hook); err == nil && fi.Mode().IsRegular() {
		henv := env
		if hasProject {
			henv = append(append([]string{}, env...), "SYNUS_PYTHON="+venvPy)
		}
		o.say("applying the Synus overlay")
		if err := run(ctx, dir, henv, "bash", hook); err != nil {
			return err
		}
	}

	if hasProject {
		if err := run(ctx, dir, env, filepath.Join(venv, "bin", "synus"), "--version"); err != nil {
			return fmt.Errorf("smoke test failed: %w", err)
		}
	}
	if err := o.writeMarker(version, installedMarker, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("record install: %w", err)
	}
	o.say("version %s installed", version)
	return nil
}

// Activate swaps the `current` symlink atomically (relative target), then prunes every
// version except the new current and the one it replaced (the rollback target).
func (o *OSEnv) Activate(version string) error {
	if !ValidVersion(version) {
		return errors.New("invalid version")
	}
	if fi, err := os.Lstat(o.versionDir(version)); err != nil {
		return err
	} else if !fi.IsDir() {
		return errors.New("version path is not a directory")
	}
	prev, _ := o.CurrentVersion()
	tmp := o.currentLink() + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(filepath.Join("versions", version), tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, o.currentLink()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if removed, err := o.Prune(version, prev); err != nil {
		o.say("could not remove old versions: %v", err)
	} else if len(removed) > 0 {
		o.say("removed old versions: %s", strings.Join(removed, ", "))
	}
	return nil
}

// Prune deletes every directory in versions/ except the given ones and the active version.
// Unfinished extractions (*.partial) are left to Extract, which cleans its own. It returns
// the removed version names.
func (o *OSEnv) Prune(keep ...string) ([]string, error) {
	keepSet := map[string]bool{}
	for _, k := range keep {
		if k != "" {
			keepSet[k] = true
		}
	}
	if cur, _ := o.CurrentVersion(); cur != "" {
		keepSet[cur] = true
	}
	ents, err := os.ReadDir(o.versionsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(o.versionsDir())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var removed []string
	var errs []error
	for _, e := range ents {
		name := e.Name()
		if keepSet[name] || !e.IsDir() || e.Type()&os.ModeSymlink != 0 || strings.HasSuffix(name, ".partial") || !ValidVersion(name) {
			continue
		}
		if err := root.RemoveAll(name); err != nil {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, name)
	}
	return removed, errors.Join(errs...)
}

// RemoveVersion deletes versions/<v>; refuses the active one.
func (o *OSEnv) RemoveVersion(version string) error {
	if !ValidVersion(version) {
		return errors.New("invalid version")
	}
	if cur, _ := o.CurrentVersion(); cur == version {
		return errors.New("refusing to remove the active version")
	}
	root, err := os.OpenRoot(o.versionsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(version)
}

// RestartAgent restarts synus-agent.service.
func (o *OSEnv) RestartAgent(ctx context.Context) error {
	if o.Services == nil {
		return errors.New("no service manager configured")
	}
	return o.Services.RestartAgent(ctx)
}

// Health runs the deep agent health check (see AgentHealthy).
func (o *OSEnv) Health(ctx context.Context) error { return AgentHealthy(ctx, o.Agent) }

// AgentHealthy is the post-update health check. The agent counts as healthy when:
//
//  1. GET /health answers 2xx;
//  2. GET /health/detailed (Bearer) answers with a pid and a gateway that is not failing;
//  3. GET /v1/toolsets (Bearer) lists at least one toolset with tools, which proves the
//     tool registry imports (a bundle with a missing dependency fails here, not in a chat).
//
// A "degraded" readiness (for example no model configured yet on a fresh node) is not a
// failure: the agent works once a model key arrives. An agent without /v1/toolsets (404)
// passes step 3, so a rollback to an older bundle is still judged healthy.
func AgentHealthy(ctx context.Context, c *hermes.Client) error {
	if c == nil {
		return errors.New("no agent client configured")
	}
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := c.Health(hctx)
	cancel()
	if err != nil {
		return fmt.Errorf("health: %w", err)
	}
	var det struct {
		PID          int    `json:"pid"`
		GatewayState string `json:"gateway_state"`
		ExitReason   any    `json:"exit_reason"`
	}
	if code, err := agentGET(ctx, c, "/health/detailed", 5*time.Second, &det); err != nil {
		return fmt.Errorf("health/detailed: %w", err)
	} else if code/100 != 2 {
		return fmt.Errorf("health/detailed: HTTP %d", code)
	}
	if det.PID <= 0 {
		return errors.New("health/detailed: no pid reported")
	}
	switch strings.ToLower(det.GatewayState) {
	case "startup_failed", "failed", "stopped", "crashed":
		return fmt.Errorf("health/detailed: gateway state %q", det.GatewayState)
	}
	var ts struct {
		Data []struct {
			Name  string   `json:"name"`
			Tools []string `json:"tools"`
		} `json:"data"`
	}
	code, err := agentGET(ctx, c, "/v1/toolsets", 15*time.Second, &ts)
	switch {
	case err != nil:
		return fmt.Errorf("toolsets: %w", err)
	case code == http.StatusNotFound:
		return nil
	case code/100 != 2:
		return fmt.Errorf("toolsets: HTTP %d (the tool registry did not load)", code)
	}
	for _, t := range ts.Data {
		if len(t.Tools) > 0 {
			return nil
		}
	}
	return errors.New("toolsets: the agent reported no tools")
}

// agentGET does an authenticated GET against the agent API and decodes a 2xx JSON body into
// out. It returns the status code; err is only set for transport or decode errors.
func agentGET(ctx context.Context, c *hermes.Client, p string, timeout time.Duration, out any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+p, nil)
	if err != nil {
		return 0, err
	}
	if c.Key != nil {
		if k := c.Key(); k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, nil
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("unreadable reply: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// Extraction limits.
const (
	maxExtractBytes = 2 << 30   // total uncompressed size
	maxEntryBytes   = 512 << 20 // any single file
	maxEntries      = 200_000
	maxNameLen      = 1024
)

// safeName validates a tar entry name and returns it cleaned (slash separated, relative).
func safeName(name string) (string, error) {
	if name == "" || len(name) > maxNameLen || strings.ContainsAny(name, "\\\x00") {
		return "", fmt.Errorf("unsafe path in bundle: %q", name)
	}
	if strings.HasPrefix(name, "/") || filepath.IsAbs(name) || (len(name) > 1 && name[1] == ':') {
		return "", fmt.Errorf("unsafe path in bundle: %q", name)
	}
	for _, el := range strings.Split(name, "/") {
		if el == ".." {
			return "", fmt.Errorf("unsafe path in bundle: %q", name)
		}
	}
	c := path.Clean(name)
	if c == "." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("unsafe path in bundle: %q", name)
	}
	return c, nil
}

// ExtractTarGz unpacks a .tar.gz into dest through an os.Root, so no write can
// escape dest. Only directories and regular files are allowed: symlinks, hard links,
// devices and FIFOs are rejected outright. Total size, entry size, entry count and
// name length are capped; setuid/setgid/sticky bits and group/other write are dropped.
func ExtractTarGz(r io.Reader, dest string) error {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("not a gzip stream: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	for entries := 0; ; entries++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if entries >= maxEntries {
			return errors.New("bundle has too many entries")
		}
		switch hdr.Typeflag {
		case tar.TypeXGlobalHeader:
			continue
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("bundle contains a link (%q); links are not allowed", hdr.Name)
		case tar.TypeDir, tar.TypeReg, tar.TypeRegA: //nolint:staticcheck // TypeRegA from old archives
		default:
			return fmt.Errorf("unsupported entry type %q in bundle: %q", hdr.Typeflag, hdr.Name)
		}
		name, err := safeName(hdr.Name)
		if err != nil {
			return err
		}
		mode := os.FileMode(hdr.Mode).Perm() &^ 0o022
		if hdr.Typeflag == tar.TypeDir {
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
			continue
		}
		if hdr.Size < 0 || hdr.Size > maxEntryBytes {
			return fmt.Errorf("bundle entry %q is too large", hdr.Name)
		}
		total += hdr.Size
		if total > maxExtractBytes {
			return errors.New("bundle is too large")
		}
		if d := path.Dir(name); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode|0o600)
		if err != nil {
			return fmt.Errorf("bundle entry %q: %w", hdr.Name, err)
		}
		n, err := io.Copy(f, io.LimitReader(tr, hdr.Size))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if n != hdr.Size {
			return fmt.Errorf("bundle entry %q is truncated", hdr.Name)
		}
	}
}
