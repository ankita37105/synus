//go:build unix

package spool

import (
	"errors"
	"os"
	"syscall"
)

// openRegularFile opens path read-only without following a symlink and without ever
// blocking on a FIFO or device (O_NONBLOCK makes open(2) return at once; the caller
// then rejects anything that is not a regular file by fstat on the descriptor).
func openRegularFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, errNotRegular // a symlink
		}
		return nil, err
	}
	return f, nil
}
