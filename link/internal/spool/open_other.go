//go:build !unix

package spool

import "os"

// openRegularFile is the non-unix variant (development only: installed nodes are
// Linux). A symlink is refused up front; the fstat check in readRegular still rejects
// anything that is not a regular file.
func openRegularFile(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, errNotRegular
	}
	return os.Open(path)
}
