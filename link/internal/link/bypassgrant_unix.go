//go:build unix

package link

import "os"

func chownPathGroup(path string, gid int) error { return os.Chown(path, -1, gid) }

func chownFileGroup(f *os.File, gid int) error { return f.Chown(-1, gid) }
