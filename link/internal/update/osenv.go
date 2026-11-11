package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/hubapi"
)

// Runner runs an external command; tests replace it.
type Runner func(ctx context.Context, dir string, env []string, name string, args ...string) error

func execRunner(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		tail := string(out)
		if len(tail) > 800 {
			tail = tail[len(tail)-800:]
		}
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(tail))
	}
	return nil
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
	Run       Runner // defaults to exec
}

func (o *OSEnv) runner() Runner {
	if o.Run != nil {
		return o.Run
	}
	return execRunner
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
	return nil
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

// Install follows scripts/synus/REQUIREMENTS.md of the bundle:
//
//  1. scripts/synus/preflight.sh --json (a failing host check aborts the install)
//  2. uv python install --no-bin --no-registry 3.14
//  3. UV_PROJECT_ENVIRONMENT=<versions/v/.venv> uv sync --locked --no-dev --python 3.14 --extra messaging
//  4. scripts/synus/install_overlay.sh with SYNUS_PYTHON=<venv python>
//  5. smoke test: <venv>/bin/synus --version
//
// Bundles without a pyproject.toml (overlay-only test bundles) skip steps 2, 3 and 5.
func (o *OSEnv) Install(ctx context.Context, version string) error {
	if !ValidVersion(version) {
		return errors.New("invalid version")
	}
	dir := o.versionDir(version)
	ctx, cancel := context.WithTimeout(ctx, 25*time.Minute)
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
		if err := run(ctx, dir, env, uv, "python", "install", "--no-bin", "--no-registry", AgentPython); err != nil {
			return err
		}
		if err := run(ctx, dir, env, uv, "sync", "--locked", "--no-dev", "--python", AgentPython, "--extra", "messaging"); err != nil {
			return err
		}
	}

	hook := filepath.Join(dir, "scripts", "synus", "install_overlay.sh")
	if fi, err := os.Lstat(hook); err == nil && fi.Mode().IsRegular() {
		henv := env
		if hasProject {
			henv = append(append([]string{}, env...), "SYNUS_PYTHON="+venvPy)
		}
		if err := run(ctx, dir, henv, "bash", hook); err != nil {
			return err
		}
	}

	if hasProject {
		if err := run(ctx, dir, env, filepath.Join(venv, "bin", "synus"), "--version"); err != nil {
			return fmt.Errorf("smoke test failed: %w", err)
		}
	}
	return nil
}

// Activate swaps the `current` symlink atomically (relative target).
func (o *OSEnv) Activate(version string) error {
	if !ValidVersion(version) {
		return errors.New("invalid version")
	}
	if fi, err := os.Lstat(o.versionDir(version)); err != nil {
		return err
	} else if !fi.IsDir() {
		return errors.New("version path is not a directory")
	}
	tmp := o.currentLink() + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(filepath.Join("versions", version), tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, o.currentLink()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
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

// Health calls the agent's /health.
func (o *OSEnv) Health(ctx context.Context) error {
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return o.Agent.Health(hctx)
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
