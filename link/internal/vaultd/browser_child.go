package vaultd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// browser-child: started by synus-vault-browser@.service as the account synus-vault-browser, once per connection.
// stdin/stdout are the activated socket. It starts a headless Chromium with --remote-debugging-pipe on a fresh
// profile under /var/lib/synus-vault-browser (0700, this account only), relays the socket to the pipe and, when the
// socket closes or the browser exits, kills the browser and deletes the profile. It never looks at the messages.

const (
	defaultBrowserDir = "/var/lib/synus-vault-browser"
	maxBrowserRuntime = 3 * time.Minute
)

var browserSearch = []string{
	"/opt/synus-vault-browser/chromium/chrome",
	"/opt/synus-vault-browser/chromium/headless_shell",
	"/usr/bin/chromium", "/usr/bin/chromium-browser", "/usr/bin/google-chrome", "/usr/bin/google-chrome-stable",
	"/snap/bin/chromium",
}

// findBrowserBinary resolves the browser executable: SYNUS_VAULT_BROWSER_BIN (set by install.sh) or a known path.
func findBrowserBinary(env string, search []string) (string, error) {
	cands := search
	if env != "" {
		cands = []string{env}
	}
	for _, p := range cands {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			continue
		}
		fi, err := os.Stat(p)
		if err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("no browser executable found (set SYNUS_VAULT_BROWSER_BIN)")
}

// browserArgs are the flags for the vault browser. No --remote-debugging-port: the only way in is the pipe.
func browserArgs(profile string, noSandbox bool) []string {
	a := []string{
		"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + profile,
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync",
		"--disable-background-networking", "--disable-component-update", "--disable-dev-shm-usage",
		"--disable-gpu", "--mute-audio", "--password-store=basic", "--use-mock-keychain",
		"--disable-breakpad", "--disable-features=Translate,MediaRouter,PasswordLeakDetection",
		"--lang=en-US", "about:blank",
	}
	if noSandbox {
		a = append([]string{"--no-sandbox"}, a...)
	}
	return a
}

func runBrowserChild(stderr io.Writer) int {
	if err := execChildPeerCheck(os.Stdin); err != nil {
		fmt.Fprintln(stderr, "browser-child:", err)
		return 1
	}
	bin, err := findBrowserBinary(os.Getenv("SYNUS_VAULT_BROWSER_BIN"), browserSearch)
	if err != nil {
		fmt.Fprintln(stderr, "browser-child:", err)
		return 1
	}
	base := os.Getenv("SYNUS_VAULT_BROWSER_DIR")
	if base == "" {
		base = defaultBrowserDir
	}
	if err := serveBrowserChild(bin, base, os.Getenv("SYNUS_VAULT_BROWSER_NOSANDBOX") == "1", os.Stdin, os.Stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "browser-child:", err)
		return 1
	}
	return 0
}

func serveBrowserChild(bin, base string, noSandbox bool, in io.ReadCloser, out io.Writer, stderr io.Writer) error {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(base, 0o700)
	sweepStaleProfiles(base)
	profile, err := os.MkdirTemp(base, "p-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(profile)
	cmdR, cmdW, err := os.Pipe() // browser reads commands on fd 3
	if err != nil {
		return err
	}
	evR, evW, err := os.Pipe() // browser writes replies and events on fd 4
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, browserArgs(profile, noSandbox)...)
	cmd.ExtraFiles = []*os.File{cmdR, evW}
	cmd.Env = []string{"HOME=" + profile, "LANG=C.UTF-8", "PATH=/usr/bin:/bin", "XDG_CONFIG_HOME=" + profile, "XDG_CACHE_HOME=" + profile}
	cmd.Stderr = stderr
	cmd.SysProcAttr = browserSysProcAttr()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start browser: %w", err)
	}
	_ = cmdR.Close()
	_ = evW.Close()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			killBrowser(cmd)
			_ = cmdW.Close()
			_ = evR.Close()
		})
	}
	defer stop()
	done := make(chan struct{}, 3)
	go func() { _, _ = io.Copy(cmdW, in); done <- struct{}{} }() // vaultd -> browser (ends when vaultd hangs up)
	go func() { _, _ = io.Copy(out, evR); done <- struct{}{} }() // browser -> vaultd (ends when the browser exits)
	go func() { _ = cmd.Wait(); done <- struct{}{} }()
	select {
	case <-done:
	case <-time.After(maxBrowserRuntime):
	}
	return nil
}

// sweepStaleProfiles removes profiles a crashed child left behind.
func sweepStaleProfiles(base string) {
	ents, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "p-") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 2*maxBrowserRuntime {
			_ = os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}
