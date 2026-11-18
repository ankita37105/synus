//go:build linux

package main

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// sysProcAttr puts the child in its own process group and kills it with the
// parent (the hub or the root supervisor).
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// hardenProcess: no core dumps, not dumpable (so even a same-uid process cannot
// ptrace it or read /proc/<pid>/mem).
func hardenProcess() {
	_ = syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 0, Max: 0})
	const prSetDumpable = 4
	_, _, _ = syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0)
}

// lockMemory pins key pages in RAM (best effort; needs RLIMIT_MEMLOCK headroom).
func lockMemory(b []byte) {
	if len(b) > 0 {
		_ = syscall.Mlock(b)
	}
}

// rootPhase implements the uid split of docs/specs/KEYD.md section 1. It runs
// first thing in main(). Started as root (the Dockerfile has no USER line) the
// hub
//
//  1. (Postgres only) prepares /data/keyd for the keyd uid and starts a tiny
//     root supervisor that runs `synus-hub keyd` as uid 10002 and restarts it;
//  2. drops itself to uid/gid 10001 (never serves as root; failure is fatal);
//  3. re-executes itself without SYNUS_MASTER_KEY in its environment, so even
//     /proc/self/environ no longer holds it.
//
// With SQLite the database file belongs to the hub uid and keyd cannot open it
// as another uid, so the hub just drops to 10001 and keyd later runs as
// 10001 ("same_uid"). Anything that goes wrong before the drop degrades to
// "same_uid" rather than failing the deploy. Started non-root: nothing to do.
func rootPhase(cfg Config) {
	if os.Geteuid() != 0 {
		return
	}
	split := cfg.DatabaseURL != "" && os.Getenv(envKeydOff) != "off" && os.Getenv(envKeydSplit) != "1"
	if split {
		if err := prepareSplit(cfg.DataDir); err != nil {
			log.Printf("keyd: uid split disabled (%v); falling back to same_uid", err)
			split = false
		}
	} else if err := fixOwnership(cfg.DataDir, hubUID, hubGID); err != nil {
		log.Printf("keyd: %v", err)
	}
	if split {
		if err := startSupervisor(cfg); err != nil {
			log.Printf("keyd: cannot start the supervisor (%v); falling back to same_uid", err)
			split = false
		}
	}
	if err := syscall.Setgroups(nil); err != nil {
		log.Fatalf("keyd: dropping supplementary groups: %v", err)
	}
	if err := syscall.Setgid(hubGID); err != nil {
		log.Fatalf("keyd: dropping to gid %d: %v", hubGID, err)
	}
	if err := syscall.Setuid(hubUID); err != nil {
		log.Fatalf("keyd: dropping to uid %d: %v", hubUID, err)
	}
	if os.Geteuid() == 0 {
		log.Fatalf("keyd: still root after the privilege drop")
	}
	_ = os.Setenv("HOME", "/home/synus")
	if !split {
		return
	}
	env := []string{}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k == "SYNUS_MASTER_KEY" || k == "NX_MASTER_KEY" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, envKeydSplit+"=1")
	exe, err := os.Executable()
	if err == nil {
		err = syscall.Exec(exe, os.Args, env) // does not return on success
	}
	// Exec failed: carry on in this process with the same view.
	log.Printf("keyd: re-exec failed (%v); continuing, SYNUS_MASTER_KEY stays in this process environment", err)
	_ = os.Setenv(envKeydSplit, "1")
}

// envKeydAdoptHub lets an operator migrating from a same_uid deployment (where
// keyd's directory is owned by the hub uid) hand that directory to keyd once.
const envKeydAdoptHub = "SYNUS_KEYD_ADOPT_HUB_OWNED"

// prepareSplit makes sure the hub uid owns the rest of /data and prepares
// /data/keyd for the keyd uid (dir 0710, group = hub gid: the hub may enter it
// and connect to the socket but cannot read master.key).
//
// The hub uid owns /data, so it could have renamed /data/keyd and planted its
// own directory or symlink. Root therefore never follows or trusts a path
// blindly: it opens the directory O_NOFOLLOW|O_DIRECTORY, checks the owner on
// the open fd and chown/chmods through that fd.
func prepareSplit(dataDir string) error {
	if err := fixOwnership(dataDir, hubUID, hubGID); err != nil {
		return err
	}
	return prepareKeydDir(filepath.Join(dataDir, "keyd"), keydUID, hubGID, os.Getenv(envKeydAdoptHub) == "1")
}

// prepareKeydDir is prepareSplit's directory step. A missing directory is
// created root-owned and then handed to owner (first creation only). An
// existing one must be a real directory owned by root or by owner; one owned by
// anyone else (the hub uid) is refused unless adoptHub is set.
func prepareKeydDir(dir string, owner, group int, adoptHub bool) error {
	fi, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	case err != nil:
		return err
	case fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir():
		return fmt.Errorf("%s is not a plain directory (%v): refusing to use it", dir, fi.Mode().Type())
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() {
		return fmt.Errorf("%s: unexpected file type", dir)
	}
	switch int(sys.Uid) {
	case owner:
		// Already keyd's: it is not writable by anyone else, nothing to adopt.
	case 0:
		if err := chownTree(dir, owner, group); err != nil {
			return fmt.Errorf("chown %s: %w", dir, err)
		}
	default:
		if !adoptHub || int(sys.Uid) != hubUID {
			return fmt.Errorf("%s is owned by uid %d (neither root nor the keyd uid %d): the hub could have planted it; "+
				"inspect it, or set %s=1 once to hand a same_uid-era directory to keyd", dir, sys.Uid, owner, envKeydAdoptHub)
		}
		log.Printf("keyd: adopting %s (owned by hub uid %d) for keyd uid %d", dir, sys.Uid, owner)
		if err := chownTree(dir, owner, group); err != nil {
			return fmt.Errorf("chown %s: %w", dir, err)
		}
	}
	if err := f.Chown(owner, group); err != nil {
		return err
	}
	return f.Chmod(0o710)
}

// chownTree Lchowns the entries below dir (never following symlinks, which it
// refuses along with multiply-linked files).
func chownTree(dir string, uid, gid int) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink", p)
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && fi.Mode().IsRegular() && st.Nlink > 1 {
			return fmt.Errorf("%s has %d hard links", p, st.Nlink)
		}
		if err := os.Lchown(p, uid, gid); err != nil {
			return err
		}
		if fi.IsDir() {
			if err := chownTree(p, uid, gid); err != nil {
				return err
			}
		}
	}
	return nil
}

// fixOwnership makes the hub uid own the data dir (a root-owned volume from an
// older root deploy would otherwise lock the hub out after the drop). It only
// walks the tree when the top directory has a different owner.
func fixOwnership(dir string, uid, gid int) error {
	fi, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			return os.Chown(dir, uid, gid)
		}
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) == uid {
		return nil
	}
	log.Printf("keyd: %s is not owned by uid %d; fixing ownership once", dir, uid)
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // best effort
		}
		_ = os.Lchown(p, uid, gid)
		return nil
	})
}

// startSupervisor runs `synus-hub keyd-supervisor` as root. It outlives the
// privilege drop of the hub (it dies with it, Pdeathsig) and restarts keyd as
// uid 10002 with backoff, which the unprivileged hub could not do itself.
func startSupervisor(cfg Config) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "keyd-supervisor")
	cmd.Env = append(os.Environ(), envKeydSplit+"=1", envKeydIso+"=uid_split",
		envKeydSocket+"="+keydSocketPath(cfg.DataDir), envKeydPeer+"="+fmt.Sprint(hubUID),
		envKeydShared+"="+boolEnv(cfg.ValkeyURL != ""))
	// Hand the supervisor this process's own stderr fd, never a pipe: rootPhase re-execs right after
	// this, which closes (O_CLOEXEC) the read end of any pipe and kills the goroutines that copy it.
	// The supervisor's first log line then hit a broken pipe, SIGPIPE killed it silently and keyd
	// (Pdeathsig) went with it, so /data/keyd/keyd.sock never appeared (seen live 2026-11-18).
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	// No Pdeathsig here: it is tied to the creating OS thread, which exec replaces.
	// The supervisor watches its parent pid instead (runSupervisor).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

// runSupervisor is the root helper: keep keyd running as its own uid.
func runSupervisor() int {
	// First, before anything can log: a write to a closed stdout/stderr must never kill the supervisor (and keyd with it).
	signal.Ignore(syscall.SIGPIPE)
	hardenProcess()
	ppid := os.Getppid()
	go func() { // die with the hub: keyd then dies with us (Pdeathsig)
		for {
			time.Sleep(time.Second)
			if os.Getppid() != ppid {
				os.Exit(0)
			}
		}
	}()
	exe, err := os.Executable()
	if err != nil {
		log.Printf("fatal: %v", err)
		return 1
	}
	superviseForever(func() *exec.Cmd {
		cmd := exec.Command(exe, "keyd")
		cmd.Env = os.Environ()
		cmd.Stdout, cmd.Stderr = newLogWriter("keyd: "), newLogWriter("keyd: ")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setpgid: true, Pdeathsig: syscall.SIGKILL,
			Credential: &syscall.Credential{Uid: keydUID, Gid: keydGID, Groups: []uint32{hubGID}},
		}
		return cmd
	})
	return 0
}
