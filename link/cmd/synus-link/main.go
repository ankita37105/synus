// Command synus-link connects a user's VPS to the Synus hub.
//
//	synus-link register --hub https://hub          (join token from $SYNUS_JOIN_TOKEN)
//	synus-link run
//	synus-link pubkey [--fingerprint]
//	synus-link secrets list | run <label> -- cmd...   (also installed as synus-secrets)
//	synus-link version
//	synus-vaultd run|migrate-env|trust-reset|status   (symlink to synus-link: the Private Vault daemon)
//
// Installer/systemd helpers: apply, install-bundle, set-local.
package main

import (
	"context"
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
	"github.com/synus/link/internal/seal"
	"github.com/synus/link/internal/secretscli"
	"github.com/synus/link/internal/spool"
	"github.com/synus/link/internal/sysinfo"
	"github.com/synus/link/internal/update"
	"github.com/synus/link/internal/vault"
	"github.com/synus/link/internal/vaultd"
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
	if strings.TrimSuffix(filepath.Base(argv[0]), ".exe") == "synus-priv" {
		args = append([]string{"priv"}, args...)
	}
	if strings.TrimSuffix(filepath.Base(argv[0]), ".exe") == "synus-send-file" {
		args = append([]string{"send-file"}, args...)
	}
	// Invoked through the synus-vaultd symlink: the Private Vault daemon (internal/vaultd).
	if strings.TrimSuffix(filepath.Base(argv[0]), ".exe") == "synus-vaultd" {
		return vaultd.Main(args, os.Stdout, os.Stderr)
	}
	if strings.TrimSuffix(filepath.Base(argv[0]), ".exe") == "synus-secrets" {
		args = append([]string{"secrets"}, args...)
	}
	if len(args) == 0 {
		usage()
		return 2
	}
	if args[0] == "priv" {
		return delegate.PrivMain(args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	}
	if args[0] == "send-file" {
		return delegate.SendFileMain(args[1:], os.Getenv, os.Stdout, os.Stderr)
	}
	if args[0] == "delegate" {
		// Needs no node state: only the local socket.
		return delegate.Main(args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	}
	if args[0] == "version" || args[0] == "--version" {
		// no paths needed: works under systemd units that set no $HOME (the installer calls this)
		fmt.Println("synus-link", config.Version)
		return 0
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
	case "agent-smoke":
		return cmdAgentSmoke(paths, args[1:], os.Stdout, os.Stderr)
	case "set-local":
		err = cmdSetLocal(paths, args[1:], os.Stdin)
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
  synus-link send-file [--task ID] <path>...   (also synus-send-file; sends files to the task's chat)
  synus-link priv [--task ID] [--data-file F|-] <verb> [args...]   (also synus-priv; one root operation, needs the user's approval)
  synus-link delegate [--task ID] [--target auto|ID] [--project SLUG] [--wait] <goal...> | wait <child_task_id>   (also synus-delegate)
  synus-link version

installer/systemd helpers:
  synus-link apply [--spool DIR]
  synus-link install-bundle --file F --version V --sha256 HEX
  synus-link agent-smoke [--timeout 90s] [--json] [--skip-health]   (exit 0 passed/skipped, 1 failed)
  synus-link set-local [--agent-version V] [--agent-key-stdin]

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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	hc := httpx.Client(0, st.InsecureDev)
	agent := hermes.FromHome(paths.Home, paths.AgentKeyFile())
	svc := &update.Services{CtlDir: paths.CtlDir(), Agent: agent, Shutdown: stop}
	if err := svc.Init(); err != nil {
		return err
	}
	state := config.ReleaseStore{P: paths}

	// A rolled-back link swap (root helper result) marks that version as failed.
	update.ReconcileSwap(paths.SwapResultFile(), state, log)
	// Link self-update needs the root-owned synus-link-swap helper the installer sets up,
	// which only exists together with the spool layout.
	var linkEnv update.LinkEnv
	var store link.Store
	var env update.Env
	if paths.Spool != "" {
		sc := &spool.Client{Dir: paths.Spool}
		store = &link.SpoolStore{Spool: sc}
		linkEnv = &update.OSLinkEnv{Version: config.Version, HubURL: hubURL.String(), NodeToken: st.NodeToken, HTTP: hc,
			DownloadTo: paths.TmpDir(), StagedPath: paths.StagedLinkFile(), RequestPath: paths.SwapRequestFile()}
		env = &update.SpoolEnv{HubURL: hubURL.String(), NodeToken: st.NodeToken, HTTP: hc, TmpDir: paths.TmpDir(),
			Spool: sc, State: state, Agent: agent, Services: svc}
	} else {
		log.Warn("SYNUS_SPOOL is not set: writing the agent home directly (development mode)")
		store = &link.DirectStore{Vault: &vault.Vault{Home: paths.Home}, Home: paths.Home}
		env = &update.OSEnv{Home: paths.Home, HubURL: hubURL.String(), NodeToken: st.NodeToken, HTTP: hc,
			TmpDir: paths.TmpDir(), Agent: agent, Services: svc}
	}
	h := &link.Handler{
		Log: log, NodeID: st.NodeID, LinkVersion: config.Version,
		AgentVersion:  func() string { return agentVersion(paths) },
		FailedVersion: state.Failed,
		Seal:          kp, Store: store, Replay: &envelope.Replay{Path: paths.ReplayFile()},
		Agent: agent, Home: paths.Home, RulesFile: paths.RulesFile(),
		LinkFiles: []string{paths.StateFile(), paths.KeyFile(), paths.ReleaseFile(), paths.RulesFile(), paths.AgentKeyFile()},
		Updater:   &update.Updater{Env: env, Link: linkEnv, State: state, Log: log, Releases: update.NewReleaseVerifier(hubURL.String(), st.NodeToken, hc)},
		Services:  svc,
		Base:      ctx,
	}
	link.SweepBypassGrants() // no run start is in flight yet: any grant left over is stale
	h.SetFiles(link.FileConfig{HubURL: hubURL.String(), NodeToken: st.NodeToken, HTTP: hc, OutboxRoot: outboxRoot(paths.Home)})
	sampler := &sysinfo.Sampler{}
	hu := &link.HostUpdater{Log: log, HubURL: hubURL.String(), NodeID: st.NodeID, NodeToken: st.NodeToken, HTTP: hc,
		CtlDir: paths.CtlDir(), StateFile: filepath.Join(paths.LinkDir(), "host-update.json"), TasksRunning: h.TasksRunning}
	h.HostUpdate = hu // hub-gated installer updates (cap host_update_gate)
	go hu.Run(ctx)
	c := &link.Client{
		URL: config.WSURL(hubURL), Token: st.NodeToken, Log: log, H: h, Sample: sampler.Sample, HTTP: hc,
		OnConnected: func() {
			hu.Connected() // check after a per-node delay unless the hub gates it
			if err := update.WriteLinkOK(paths.LinkOKFile()); err != nil {
				log.Debug("could not write link-ok", "error", err)
			}
		},
	}
	attrs := []any{"version", config.Version, "node_id", st.NodeID, "hub", hubURL.Host, "key_fingerprint", kp.Fingerprint()}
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
	sha := fs.String("sha256", "", "expected sha256 (announced by the hub, already verified)")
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

// cmdSetLocal records installer-provided local state in the link state dir.
func cmdSetLocal(paths config.Paths, args []string, stdin io.Reader) error {
	fs := flag.NewFlagSet("set-local", flag.ContinueOnError)
	version := fs.String("agent-version", "", "installed agent version")
	keyStdin := fs.Bool("agent-key-stdin", false, "read the agent API_SERVER_KEY from stdin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version != "" {
		if !update.ValidVersion(*version) {
			return errors.New("--agent-version needs a valid version")
		}
		if err := (config.ReleaseStore{P: paths}).SetAgentVersion(*version); err != nil {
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

// outboxRoot is where the agent drops files for the chat: $SYNUS_OUTBOX, else <agent home's parent>/synus/outbox
// (~/synus/outbox for the default ~/.synus).
func outboxRoot(home string) string {
	if d := strings.TrimSpace(os.Getenv("SYNUS_OUTBOX")); d != "" {
		return d
	}
	return filepath.Join(filepath.Dir(filepath.Clean(home)), "synus", "outbox")
}

// agentUser is the account (besides link's own) allowed on the delegation socket.
func agentUser() string {
	if u := strings.TrimSpace(os.Getenv("SYNUS_AGENT_USER")); u != "" {
		return u
	}
	return "synus"
}
