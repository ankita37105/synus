//go:build windows

package fsutil

import "os"

// Windows (dev only): the in-process mutex is the lock.
func flock(*os.File) error   { return nil }
func funlock(*os.File) error { return nil }
