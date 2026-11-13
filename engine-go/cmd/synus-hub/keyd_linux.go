//go:build linux

package main

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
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

// prepareSplit creates /data/keyd for the keyd uid (dir 0710, group = hub gid:
// the hub may enter it and connect to the socket but cannot read master.key)
// and makes sure the hub uid owns the rest of /data.
func prepareSplit(dataDir string) error {
	if err := fixOwnership(dataDir, hubUID, hubGID); err != nil {
		return err
	}
	dir := filepath.Join(dataDir, "keyd")
	if err := os.MkdirAll(dir, 0o710); err != nil {
		return err
	}
	// A key written by an earlier same_uid run is owned by the hub uid: hand the
	// whole directory to keyd so it keeps using the same key.
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, keydUID, hubGID)
	})
	if err != nil {
		return fmt.Errorf("chown %s: %w", dir, err)
	}
	return os.Chmod(dir, 0o710)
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
	cmd.Stdout, cmd.Stderr = newLogWriter("keyd-supervisor: "), newLogWriter("keyd-supervisor: ")
	// No Pdeathsig here: it is tied to the creating OS thread, which exec replaces.
	// The supervisor watches its parent pid instead (runSupervisor).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

// runSupervisor is the root helper: keep keyd running as its own uid.
func runSupervisor() int {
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
