//go:build linux

package keyd

import (
	"fmt"
	"io"
	"os"
	"syscall"
)

// openNoFollow makes open(2) fail (ELOOP) when the final path component is a
// symlink, so a planted link cannot redirect the key file.
const openNoFollow = syscall.O_NOFOLLOW

// readKeyFileSafe opens master.key with O_NOFOLLOW and refuses it unless it is
// a regular file owned by the current uid with mode 0600 (KEYD.md section 1).
func readKeyFileSafe(p string) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, &KeyFileError{Err: fmt.Errorf("not a regular file (%v)", fi.Mode().Type())}
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		if int(st.Uid) != os.Geteuid() {
			return nil, &KeyFileError{Err: fmt.Errorf("owned by uid %d, expected %d", st.Uid, os.Geteuid())}
		}
		if st.Nlink > 1 {
			return nil, &KeyFileError{Err: fmt.Errorf("has %d hard links", st.Nlink)}
		}
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		return nil, &KeyFileError{Err: fmt.Errorf("mode is %04o, expected 0600", perm)}
	}
	return io.ReadAll(io.LimitReader(f, 1<<16))
}
