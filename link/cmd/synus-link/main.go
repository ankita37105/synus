// Command synus-link connects a user's VPS to the Synus hub.
//
//	synus-link register --hub https://hub          (join token from $SYNUS_JOIN_TOKEN)
//	synus-link run
//	synus-link pubkey [--fingerprint]
//	synus-link secrets list | run <label> -- cmd...   (also installed as synus-secrets)
//	synus-link version | release-pubkey
//
// Installer/systemd helpers: apply, install-bundle, verify-artifact, set-local.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/synus/link/internal/config"
	"github.com/synus/link/internal/delegate"
	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/httpx"
	"github.com/synus/link/internal/hubapi"
	"github.com/synus/link/internal/link"
	"github.com/synus/link/internal/release"
	"github.com/synus/link/internal/seal"
	"github.com/synus/link/internal/secretscli"
	"github.com/synus/link/internal/spool"
	"github.com/synus/link/internal/sysinfo"
	"github.com/synus/link/internal/update"
	"github.com/synus/link/internal/vault"
)

func main() {
	os.Exit(realMain(os.Args))
}

func realMain(argv []string) int {
	args := argv[1:]
	// Invoked through the synus-secrets symlink.
	if strings.TrimSuffix(filepath.Base(argv[0]), ".exe") == "synus-delegate" {
		args = append([]string{"delegate"}, args...)
	}
	if strings.TrimSuffix(filepath.Base(argv[0]), ".exe") == "synus-secrets" {
		args = append([]string{"secrets"}, args...)
	}
	if len(args) == 0 {
		usage()
		return 2
	}
	if args[0] == "delegate" {
		// Needs no node state: only the local socket.
		return delegate.Main(args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	}
	paths, err := config.FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	switch args[0] {
	case "register":
		err = cmdRegister(paths, args[1:])
	case "run":
		err = cmdRun(paths, args[1:])
	case "pubkey":
		err = cmdPubkey(paths, args[1:], os.Stdout)
	case "secrets":
		return secretscli.Main(paths.Home, args[1:], os.Stdout, os.Stderr)
	case "apply":
		err = cmdApply(paths, args[1:])
	case "install-bundle":
		err = cmdInstallBundle(paths, args[1:])
	case "verify-artifact":
		err = cmdVerifyArtifact(args[1:], os.Stdout)
	case "set-local":
		err = cmdSetLocal(paths, args[1:], os.Stdin)
	case "release-pubkey":
		fmt.Println(strings.TrimSpace(release.PublicKeyB64))
	case "version", "--version":
		fmt.Println("synus-link", config.Version)
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  SYNUS_JOIN_TOKEN=<token> synus-link register --hub <https-url> [--insecure-dev] [--force]
  synus-link run [--debug]
  synus-link pubkey [--fingerprint]
  synus-link secrets list | run <label> -- <command> [args...]
  synus-link delegate [--task ID] [--target auto|ID] [--project SLUG] [--wait] <goal...> | wait <child_task_id>   (also synus-delegate)
  synus-link version | release-pubkey

installer/systemd helpers:
  synus-link apply [--spool DIR]
  synus-link install-bundle --file F --version V --sha256 HEX
  synus-link verify-artifact --file F --manifest M --sig S --name NAME [--min-seq N] [--active-version V]
  synus-link set-local [--agent-version V --agent-seq N] [--agent-key-stdin]

Environment: SYNUS_HOME (agent home, default ~/.synus), SYNUS_LINK_STATE (link state,
default $SYNUS_HOME/link), SYNUS_SPOOL (apply spool; unset = write the agent home directly).`)
}

func newLogger(debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

func cmdRegister(paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("register", flag.ContinueOnError)
	hub := fs.String("hub", "", "hub base URL (https)")
	tokenFlag := fs.String("join-token", "", "one-time join token (prefer $SYNUS_JOIN_TOKEN: argv is visible in ps)")
	insecure := fs.Bool("insecure-dev", false, "allow http://localhost hub (testing only)")
	force := fs.Bool("force", false, "re-register even if this node already is")
	if err := fs.Parse(args); err != nil {
		return err
	}
	token := strings.TrimSpace(os.Getenv("SYNUS_JOIN_TOKEN"))
	if *tokenFlag != "" {
		fmt.Fprintln(os.Stderr, "warning: --join-token is visible to other users in the process list; use SYNUS_JOIN_TOKEN")
		if token == "" {
			token = *tokenFlag
		}
	}
	if *hub == "" || token == "" {
		return errors.New("--hub and a join token (SYNUS_JOIN_TOKEN) are required")
	}
	u, err := config.ValidateHubURL(*hub, *insecure)
	if err != nil {
		return err
	}
	if _, err := paths.LoadState(); err == nil && !*force {
		return errors.New("this node is already registered (use --force to replace)")
	}
	// The only place a node key is ever generated (L2).
	kp, err := seal.LoadOrCreate(paths.KeyFile())
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	res, err := hubapi.Register(context.Background(), httpx.Client(30*time.Second, *insecure), u.String(), hubapi.RegisterRequest{
		JoinToken: token, PubKey: kp.PublicB64(), PubKeyFingerprint: kp.Fingerprint(),
		AgentVersion: agentVersion(paths), Hostname: host,
	})
	if err != nil {
		return err
	}
	if err := paths.SaveState(&config.State{
		HubURL: u.String(), NodeID: res.NodeID, NodeToken: res.NodeToken, InsecureDev: *insecure,
	}); err != nil {
		return err
	}
	fmt.Printf("registered as node %s\nnode key fingerprint: %s\n", res.NodeID, kp.Fingerprint())
	return nil
}

func loadKey(paths config.Paths) (*seal.Keypair, error) {
	return seal.Load(paths.KeyFile(), func(msg string) { fmt.Fprintln(os.Stderr, "warning:", msg) })
}

func cmdPubkey(paths config.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("pubkey", flag.ContinueOnError)
	fp := fs.Bool("fingerprint", false, "print the fingerprint to compare in the Synus app")
	if err := fs.Parse(args); err != nil {
		return err
	}
	kp, err := loadKey(paths)
	if err != nil {
		return err
	}
	if *fp {
		fmt.Fprintln(out, kp.Fingerprint())
		return nil
	}
	fmt.Fprintln(out, kp.PublicB64())
	return nil
}

func agentVersion(paths config.Paths) string {
	if r, err := paths.LoadRelease(); err == nil && r.AgentVersion != "" {
		return r.AgentVersion
	}
	env := &update.OSEnv{Home: paths.Home}
	if v, err := env.CurrentVersion(); err == nil && v != "" {
		return v
	}
	return "unknown"
}

func cmdRun(paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	debug := fs.Bool("debug", os.Getenv("SYNUS_LOG_LEVEL") == "debug", "verbose logging (frame types only; never secret values)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := newLogger(*debug)

	st, err := paths.LoadState()
	if err != nil {
		return err
	}
	hubURL, err := config.ValidateHubURL(st.HubURL, st.InsecureDev)
	if err != nil {
		return err
	}
	// L2: run never creates a key; a missing key means the node was never registered.
	kp, err := seal.Load(paths.KeyFile(), func(msg string) { log.Warn(msg) })
	if err != nil {
		return err
	}
	releaseKey, err := release.PinnedKey("")
	if err != nil {
		log.Warn("no release key pinned; agent updates are disabled", "error", err)
		releaseKey = nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	hc := httpx.Client(0, st.InsecureDev)
	agent := hermes.FromHome(paths.Home, paths.AgentKeyFile())
	svc := &update.Services{CtlDir: paths.CtlDir(), Agent: agent, Shutdown: stop}
	if err := svc.Init(); err != nil {
		return err
	}
	seq := config.ReleaseStore{P: paths}

	var store link.Store
	var env update.Env
	if paths.Spool != "" {
		sc := &spool.Client{Dir: paths.Spool}
		store = &link.SpoolStore{Spool: sc}
		env = &update.SpoolEnv{HubURL: hubURL.String(), NodeToken: st.NodeToken, HTTP: hc, TmpDir: paths.TmpDir(),
			Spool: sc, Seq: seq, Agent: agent, Services: svc}
	} else {
		log.Warn("SYNUS_SPOOL is not set: writing the agent home directly (development mode)")
		store = &link.DirectStore{Vault: &vault.Vault{Home: paths.Home}, Home: paths.Home}
		env = &update.OSEnv{Home: paths.Home, HubURL: hubURL.String(), NodeToken: st.NodeToken, HTTP: hc,
			TmpDir: paths.TmpDir(), Agent: agent, Services: svc}
	}
	h := &link.Handler{
		Log: log, NodeID: st.NodeID, LinkVersion: config.Version,
		AgentVersion: func() string { return agentVersion(paths) },
		Seal:         kp, Store: store, Replay: &envelope.Replay{Path: paths.ReplayFile()},
		Agent: agent, Home: paths.Home, RulesFile: paths.RulesFile(),
		LinkFiles: []string{paths.StateFile(), paths.KeyFile(), paths.ReleaseFile(), paths.RulesFile(), paths.AgentKeyFile()},
		Updater:   &update.Updater{Env: env, Key: releaseKey, Seq: seq, Log: log},
		Services:  svc,
		Base:      ctx,
	}
	sampler := &sysinfo.Sampler{}
	c := &link.Client{
		URL: config.WSURL(hubURL), Token: st.NodeToken, Log: log, H: h, Sample: sampler.Sample, HTTP: hc,
	}
	attrs := []any{"version", config.Version, "node_id", st.NodeID, "hub", hubURL.Host, "key_fingerprint", kp.Fingerprint()}
	if releaseKey != nil {
		attrs = append(attrs, "release_key", release.Fingerprint(releaseKey))
	}
	startDelegationSocket(ctx, log, paths, h)
	log.Info("synus-link starting", attrs...)
	return c.Run(ctx)
}

// cmdApply drains the spool as the agent user (ExecStart of synus-apply.service).
func cmdApply(paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	dir := fs.String("spool", paths.Spool, "spool directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("--spool (or SYNUS_SPOOL) is required")
	}
	log := newLogger(false)
	ctx := context.Background()
	return spool.Process(*dir, log, func(j spool.Job) spool.Result {
		res := link.ApplyJob(ctx, paths.Home, *dir, j)
		if !res.OK {
			log.Warn("apply job failed", "op", j.Op, "error", res.Error)
		}
		return res
	})
}

// cmdInstallBundle extracts, installs and activates an already verified bundle. The
// installer runs it as the agent user for the first install.
func cmdInstallBundle(paths config.Paths, args []string) error {
	fs := flag.NewFlagSet("install-bundle", flag.ContinueOnError)
	file := fs.String("file", "", "bundle tarball")
	version := fs.String("version", "", "bundle version")
	sha := fs.String("sha256", "", "expected sha256 (from the verified manifest)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" || !update.ValidVersion(*version) || len(*sha) != 64 {
		return errors.New("--file, --version and --sha256 are required")
	}
	o := &update.OSEnv{Home: paths.Home}
	ctx := context.Background()
	if err := o.Extract(ctx, *file, *version, *sha); err != nil {
		return fmt.Errorf("extract: %w", err)
	}
	if err := o.Install(ctx, *version); err != nil {
		_ = o.RemoveVersion(*version)
		return fmt.Errorf("install: %w", err)
	}
	return o.Activate(*version)
}

// cmdVerifyArtifact checks a downloaded artifact against its release manifest and
// signature with the pinned key and prints "version seq sha256".
func cmdVerifyArtifact(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("verify-artifact", flag.ContinueOnError)
	file := fs.String("file", "", "artifact")
	manifest := fs.String("manifest", "", "manifest file (raw bytes) or - for base64 in --manifest-b64")
	manifestB64 := fs.String("manifest-b64", "", "base64 manifest (X-Synus-Manifest)")
	sigPath := fs.String("sig", "", "file holding the base64 signature")
	sigB64 := fs.String("sig-b64", "", "base64 signature (X-Synus-Signature)")
	name := fs.String("name", "", "required manifest file name")
	minSeq := fs.Uint64("min-seq", 0, "last installed seq (the artifact must be newer)")
	active := fs.String("active-version", "", "currently installed version (same seq allowed for it)")
	keyFile := fs.String("pubkey-file", "", "release key file when none is compiled in (default /etc/synus/release.pub)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key, err := release.PinnedKey(*keyFile)
	if err != nil {
		return err
	}
	var raw, sig []byte
	switch {
	case *manifest != "":
		if raw, err = os.ReadFile(*manifest); err != nil {
			return err
		}
	case *manifestB64 != "":
		if raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(*manifestB64)); err != nil {
			return errors.New("manifest is not base64")
		}
	default:
		return release.ErrUnsigned
	}
	s := *sigB64
	if *sigPath != "" {
		b, err := os.ReadFile(*sigPath)
		if err != nil {
			return err
		}
		s = string(b)
	}
	if sig, err = base64.StdEncoding.DecodeString(strings.TrimSpace(s)); err != nil || len(sig) == 0 {
		return release.ErrUnsigned
	}
	m, err := release.Verify(key, raw, sig)
	if err != nil {
		return err
	}
	if *name != "" && m.File != *name {
		return fmt.Errorf("manifest is for %q, expected %q", m.File, *name)
	}
	if err := release.CheckSeq(m, *minSeq, *active); err != nil {
		return err
	}
	if *file != "" {
		got, err := update.FileSHA256(*file)
		if err != nil {
			return err
		}
		if got != m.SHA256 {
			return errors.New("artifact sha256 does not match the signed manifest")
		}
	}
	fmt.Fprintf(out, "%s %d %s\n", m.Version, m.Seq, m.SHA256)
	return nil
}

// cmdSetLocal records installer-provided local state in the link state dir.
func cmdSetLocal(paths config.Paths, args []string, stdin io.Reader) error {
	fs := flag.NewFlagSet("set-local", flag.ContinueOnError)
	version := fs.String("agent-version", "", "installed agent version")
	seq := fs.Uint64("agent-seq", 0, "installed agent release seq")
	keyStdin := fs.Bool("agent-key-stdin", false, "read the agent API_SERVER_KEY from stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version != "" {
		if !update.ValidVersion(*version) || *seq == 0 {
			return errors.New("--agent-version needs a valid version and --agent-seq >= 1")
		}
		if err := paths.SaveRelease(config.Release{AgentVersion: *version, AgentSeq: *seq}); err != nil {
			return err
		}
	}
	if *keyStdin {
		b, err := io.ReadAll(io.LimitReader(stdin, 4096))
		if err != nil {
			return err
		}
		k := strings.TrimSpace(string(b))
		if k == "" || strings.ContainsAny(k, " \t\r\n") {
			return errors.New("invalid agent API key on stdin")
		}
		if err := writeSecretFile(paths.AgentKeyFile(), k+"\n"); err != nil {
			return err
		}
	}
	return nil
}

func writeSecretFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// startDelegationSocket serves `synus-delegate` on the local unix socket. Failure only
// disables delegation (for example on a platform without unix sockets).
func startDelegationSocket(ctx context.Context, log *slog.Logger, paths config.Paths, h *link.Handler) {
	sock := paths.SockFile()
	l, err := delegate.Listen(delegate.ListenOptions{
		Path:          sock,
		Group:         strings.TrimSpace(os.Getenv("SYNUS_SOCK_GROUP")),
		GroupFromPath: paths.Spool,
		AgentUser:     agentUser(),
	})
	if err != nil {
		log.Warn("local delegation socket disabled", "path", sock, "error", err)
		return
	}
	if l.Warning != "" {
		log.Warn("local delegation socket", "warning", l.Warning)
	}
	srv := &delegate.Server{Broker: h, Auth: l.Auth, Log: log}
	log.Info("delegation socket ready", "path", sock)
	go func() {
		if err := srv.Serve(ctx, l.Listener); err != nil {
			log.Warn("delegation socket stopped", "error", err)
		}
		delegate.Cleanup(sock)
	}()
}

// agentUser is the account (besides link's own) allowed on the delegation socket.
func agentUser() string {
	if u := strings.TrimSpace(os.Getenv("SYNUS_AGENT_USER")); u != "" {
		return u
	}
	return "synus"
}
