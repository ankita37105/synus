package main

// keydctl.go: the hub-process side of synus-keyd. It starts (or, after the
// root phase, connects to) the sidecar, reports the isolation level and builds
// the connector manager and hub-key service on top of it. When keyd cannot be
// started the hub falls back to the legacy in-process keys and says so.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/keyd"
)

// keydRuntime is what the hub holds about its key custodian.
type keydRuntime struct {
	childPID atomic.Int64 // pid of the running keyd child (0 when none / not ours)
	mode     string       // uid_split | same_uid | in_process
	note     string
	cust     *keyd.Custody // nil when in_process
	client   *keyd.Client
	cancel   context.CancelFunc
	ctx      context.Context
	wg       sync.WaitGroup
}

var errNoKeyd = errors.New("this needs the key service, which is not running (isolation: in_process)")

// Isolation reports the level for the admin panel.
func (k *keydRuntime) Isolation() (string, string) { return k.mode, k.note }

// Stats returns keyd's statistics (or a stub when keyd is not running).
func (k *keydRuntime) Stats(ctx context.Context) (keyd.Stats, error) {
	if k.cust == nil {
		return keyd.Stats{Isolation: "in_process", Legacy: true}, nil
	}
	return k.cust.Stats(ctx)
}

func (k *keydRuntime) LeasePut(ctx context.Context, userID, connectorID string, dek []byte, ttl time.Duration, source string) (time.Time, error) {
	if k.cust == nil {
		return time.Time{}, errNoKeyd
	}
	return k.cust.LeasePut(ctx, userID, connectorID, dek, ttl, source)
}

func (k *keydRuntime) LeaseDrop(ctx context.Context, userID, connectorID string) error {
	if k.cust == nil {
		return errNoKeyd
	}
	return k.cust.LeaseDrop(ctx, userID, connectorID)
}

func (k *keydRuntime) LeaseStatus(ctx context.Context, userID, connectorID string) (bool, time.Time, error) {
	if k.cust == nil {
		return false, time.Time{}, nil
	}
	return k.cust.LeaseStatus(ctx, userID, connectorID)
}

func (k *keydRuntime) ZKEnable(ctx context.Context, userID, connectorID string, dek []byte, ttl time.Duration) (time.Time, error) {
	if k.cust == nil {
		return time.Time{}, errNoKeyd
	}
	return k.cust.ZKEnable(ctx, userID, connectorID, dek, ttl)
}

func (k *keydRuntime) ZKDisable(ctx context.Context, userID, connectorID string) error {
	if k.cust == nil {
		return errNoKeyd
	}
	return k.cust.ZKDisable(ctx, userID, connectorID)
}

// Close stops the child supervisor (keyd dies with it).
func (k *keydRuntime) Close() {
	if k.cancel != nil {
		k.cancel()
	}
	if k.client != nil {
		k.client.Close()
	}
	k.wg.Wait()
}

// Handoff is called once the hub has built everything that needed the master
// key. With a healthy keyd the key bytes are wiped: from here on this process
// holds no master key. (Go cannot wipe the immutable environment strings, see
// docs/specs/KEYD.md; with the uid split the re-exec already removed them.)
func (k *keydRuntime) Handoff(master []byte) {
	if k.cust != nil {
		clear(master)
		_ = os.Unsetenv("SYNUS_MASTER_KEY")
		_ = os.Unsetenv("NX_MASTER_KEY")
	}
}

// HubKeys builds the model-key service on keyd, or on the legacy in-process
// key when keyd is not running.
func (k *keydRuntime) HubKeys(st contracts.Store, master []byte) (hubkeys.Service, error) {
	if k.cust == nil {
		return hubkeys.New(st, master)
	}
	svc, err := hubkeys.NewWithCrypter(st, k.cust)
	if err != nil {
		return nil, err
	}
	k.wg.Add(1)
	go func() { // lazy v1 -> v2 migration of stored model keys, 20 keys/s
		defer k.wg.Done()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			hubkeys.UpgradeAll(k.ctx, svc)
			select {
			case <-k.ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return svc, nil
}

// Connectors builds the connector manager on keyd (no key, no refresh tokens
// in this process), or the legacy in-process manager when keyd is not running.
func (k *keydRuntime) Connectors(cs connectors.Store, master []byte, cfg connectors.Config) (*connectors.Manager, error) {
	if k.cust == nil {
		return connectors.New(cs, master, cfg)
	}
	return connectors.NewWithCustody(cs, k.cust, cfg)
}

// keydUnderTest reports whether this is a `go test` binary, where os.Executable()
// is the test binary and must not be spawned as a keyd child. Tests that want a
// real child set keydSpawnInTests (their TestMain dispatches the keyd subcommand).
var keydSpawnInTests bool

func keydUnderTest() bool { return flag.Lookup("test.v") != nil && !keydSpawnInTests }

// startKeyd starts or connects to keyd. It never returns nil.
func startKeyd(ctx context.Context, cfg Config) *keydRuntime {
	rt := &keydRuntime{mode: "in_process"}
	switch {
	case os.Getenv(envKeydOff) == "off":
		rt.note = "disabled by SYNUS_KEYD=off: keys are held by the hub process (legacy)"
		return rt
	case keydUnderTest():
		rt.note = "running under go test"
		return rt
	}
	kctx, cancel := context.WithCancel(ctx)
	rt.ctx, rt.cancel = kctx, cancel

	var endpoint string
	if os.Getenv(envKeydSplit) == "1" {
		// The root supervisor (started before the privilege drop) owns keyd.
		endpoint = "unix:" + keydSocketPath(cfg.DataDir)
	} else {
		ep, build, err := localKeydSpawn(cfg)
		if err != nil {
			cancel()
			rt.cancel, rt.ctx = nil, nil
			rt.note = fmt.Sprintf("keyd could not be prepared (%v): keys are held by the hub process (legacy)", err)
			log.Printf("keyd: WARNING %s", rt.note)
			return rt
		}
		endpoint = ep
		rt.wg.Add(1)
		go func() {
			defer rt.wg.Done()
			superviseUntil(kctx, build, func(p int) { rt.childPID.Store(int64(p)) })
		}()
	}
	client, err := keyd.Dial(endpoint)
	if err != nil {
		cancel()
		rt.cancel, rt.ctx = nil, nil
		rt.note = fmt.Sprintf("keyd endpoint: %v", err)
		return rt
	}
	client.Attempts = 1
	pi, perr := waitPing(kctx, client, 10*time.Second)
	client.Attempts, client.Backoff = 3, 200*time.Millisecond
	if perr != nil {
		if os.Getenv(envKeydSplit) == "1" {
			// Split mode cannot fall back (the master key is not in this process):
			// connector calls fail with a clear error until keyd is up.
			rt.mode, rt.client, rt.cust = "uid_split", client, keyd.NewCustody(client)
			rt.note = fmt.Sprintf("keyd is not answering yet (%v); connector and cloud-key calls fail until it does", perr)
			log.Printf("keyd: WARNING %s", rt.note)
			return rt
		}
		client.Close()
		cancel()
		rt.cancel, rt.ctx = nil, nil
		rt.wg.Wait()
		rt.note = fmt.Sprintf("keyd did not start (%v): keys are held by the hub process (legacy, v1 blobs only)", perr)
		log.Printf("keyd: WARNING keyd_degraded: %s", rt.note)
		return rt
	}
	rt.client, rt.cust, rt.mode = client, keyd.NewCustody(client), pi.Isolation
	switch pi.Isolation {
	case "uid_split":
		rt.note = "key custody runs as its own uid; the web process cannot read the key files"
	default:
		rt.note = "isolation degraded: keyd runs as the same uid as the hub (protects database dumps, not a compromised hub process); run the container as root with the uid split, see docs/specs/KEYD.md"
	}
	log.Printf("keyd: connected (isolation=%s)", rt.mode)
	return rt
}

func waitPing(ctx context.Context, c *keyd.Client, d time.Duration) (keyd.PingResult, error) {
	deadline := time.Now().Add(d)
	var last error
	for time.Now().Before(deadline) && ctx.Err() == nil {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		pi, err := keyd.NewCustody(c).Ping(cctx)
		cancel()
		if err == nil {
			return pi, nil
		}
		last = err
		time.Sleep(150 * time.Millisecond)
	}
	if last == nil {
		last = errors.New("timeout")
	}
	return keyd.PingResult{}, last
}

// localKeydSpawn prepares the endpoint and a builder for the keyd child that
// runs as the hub's own uid ("same_uid").
func localKeydSpawn(cfg Config) (endpoint string, build func() *exec.Cmd, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	env := append(os.Environ(),
		envKeydIso+"=same_uid",
		envKeydShared+"="+boolEnv(cfg.ValkeyURL != ""),
		envKeydPeer+"="+fmt.Sprint(os.Getuid()),
		envKeydWatch+"=1")
	if runtime.GOOS == "linux" {
		sock := keydSocketPath(cfg.DataDir)
		if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
			dir, derr := os.MkdirTemp("", "synus-keyd-")
			if derr != nil {
				return "", nil, derr
			}
			sock = filepath.Join(dir, "keyd.sock")
		}
		env = append(env, envKeydSocket+"="+sock)
		endpoint = "unix:" + sock
	} else {
		// No peer credentials here (development hosts): loopback tcp + token.
		l, lerr := net.Listen("tcp", "127.0.0.1:0")
		if lerr != nil {
			return "", nil, lerr
		}
		addr := l.Addr().String()
		_ = l.Close()
		tok := make([]byte, 24)
		_, _ = rand.Read(tok)
		token := hex.EncodeToString(tok)
		env = append(env, envKeydAddr+"="+addr, envKeydToken+"="+token)
		endpoint = "tcp:" + addr + "#" + token
	}
	build = func() *exec.Cmd {
		cmd := exec.Command(exe, "keyd")
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = newLogWriter("keyd: "), newLogWriter("keyd: ")
		cmd.SysProcAttr = sysProcAttr()
		_, _ = cmd.StdinPipe() // closed when we die: the child watches it (envKeydWatch)
		return cmd
	}
	return endpoint, build, nil
}

// superviseUntil runs the child, restarting it with backoff (1 s, 2 s, ... 30 s,
// reset after a run of 30 s) until ctx ends.
func superviseUntil(ctx context.Context, build func() *exec.Cmd, onStart func(pid int)) {
	runtime.LockOSThread() // Pdeathsig is tied to the creating thread
	backoff := time.Second
	for ctx.Err() == nil {
		cmd := build()
		started := time.Now()
		if err := cmd.Start(); err != nil {
			log.Printf("keyd: start failed: %v", err)
		} else {
			if onStart != nil {
				onStart(cmd.Process.Pid)
			}
			done := make(chan struct{})
			go func() {
				select {
				case <-ctx.Done():
					_ = cmd.Process.Kill()
				case <-done:
				}
			}()
			err := cmd.Wait()
			close(done)
			if ctx.Err() != nil {
				return
			}
			log.Printf("keyd: exited (%v); restarting in %s", err, backoff)
		}
		if time.Since(started) > 30*time.Second {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

// superviseForever is superviseUntil for the root supervisor process.
func superviseForever(build func() *exec.Cmd) { superviseUntil(context.Background(), build, nil) }

// logWriter forwards child output to the hub log, one prefixed line each.
type logWriter struct {
	mu     sync.Mutex
	prefix string
	buf    bytes.Buffer
}

func newLogWriter(prefix string) *logWriter { return &logWriter{prefix: prefix} }

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		line, err := w.buf.ReadString('\n')
		if err != nil {
			w.buf.WriteString(line) // incomplete line: keep for the next write
			break
		}
		// The child's own log lines carry a timestamp: drop it.
		line = strings.TrimRight(line, "\r\n")
		if len(line) > 20 && line[4] == '/' && line[7] == '/' {
			line = line[20:]
		}
		log.Printf("%s%s", w.prefix, line)
	}
	if w.buf.Len() > 64<<10 {
		w.buf.Reset()
	}
	return len(p), nil
}

func boolEnv(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// deriveLocalKey is the key the hub process itself keeps for its own at-rest
// needs (the store's legacy sealing helper): derived from the session signing
// secret, never from the master key, so the process holds no master key.
func deriveLocalKey(tokenSecret []byte) []byte {
	m := hmac.New(sha256.New, tokenSecret)
	m.Write([]byte("synus-hub/local-key/v1"))
	return m.Sum(nil)
}
