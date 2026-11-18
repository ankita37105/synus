//go:build unix

package link

import (
	"os"
	"syscall"
)

const openNoFollowFlag = syscall.O_NOFOLLOW

func fileGID(fi os.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Gid, true
}
