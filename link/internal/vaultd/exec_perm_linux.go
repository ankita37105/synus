//go:build linux

package vaultd

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

// agentWritable reports whether uid could replace path: it owns the file or one of its parent directories,
// or a group it belongs to (or everyone) may write there. A world-writable directory with the sticky bit does
// not count (the agent cannot replace entries it does not own). Unknown uid or any error: true.
func agentWritable(path string, uid int) bool {
	if uid <= 0 {
		return true
	}
	groups := map[uint32]bool{}
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		if g, err := strconv.ParseUint(u.Gid, 10, 32); err == nil {
			groups[uint32(g)] = true
		}
		if gs, err := u.GroupIds(); err == nil {
			for _, s := range gs {
				if g, err := strconv.ParseUint(s, 10, 32); err == nil {
					groups[uint32(g)] = true
				}
			}
		}
	}
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		fi, err := os.Stat(p)
		if err != nil {
			return true
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return true
		}
		if int(st.Uid) == uid {
			return true
		}
		m := fi.Mode()
		sticky := m&os.ModeSticky != 0 && fi.IsDir()
		if m.Perm()&0o002 != 0 && !sticky {
			return true
		}
		if m.Perm()&0o020 != 0 && groups[st.Gid] && !sticky {
			return true
		}
		if filepath.Dir(p) == p {
			return false
		}
	}
}
