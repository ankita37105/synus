//go:build unix

package link

import (
	"os"
	"syscall"
)

// openReadFlags: refuse symlinks and never block on a FIFO.
const openReadFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// ownedByCurrentUser reports whether fi is owned by this process's uid.
func ownedByCurrentUser(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

func fileGID(fi os.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Gid, true
}
