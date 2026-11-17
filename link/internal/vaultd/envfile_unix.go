//go:build !windows

package vaultd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Hardened file access for paths the node agent controls (secrets/env.json is
// migrated by root but lives in the agent's home). Every open uses O_NOFOLLOW, the
// opened descriptor is fstat'ed (never the path), and the unlink goes through
// unlinkat on a directory descriptor, so swapping the file or a directory for a
// symlink between check and use cannot redirect a root-side write or delete.

const maxSecureRead = 16 << 20

// secureOpen opens base inside its parent directory. With strict set, every
// directory on the way (resolved once, then walked component by component with
// O_NOFOLLOW) must be owned by root or by the owner of the immediate parent and must
// not be writable by group or others (root-owned sticky directories such as /tmp
// excepted), and the file must be owned by the owner of the immediate parent and have
// a single link. The returned dirfd must be closed by the caller.
func secureOpen(path string, flag int, strict bool) (f *os.File, dirfd int, base string, err error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, -1, "", err
	}
	base = filepath.Base(abs)
	dir := filepath.Dir(abs)
	if r, e := filepath.EvalSymlinks(dir); e == nil {
		dir = r
	} else if errors.Is(e, fs.ErrNotExist) {
		return nil, -1, "", e
	}
	dirfd, owner, err := walkDirs(dir, strict)
	if err != nil {
		return nil, -1, "", err
	}
	fd, err := unix.Openat(dirfd, base, flag|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(dirfd)
		return nil, -1, "", &fs.PathError{Op: "open", Path: abs, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		unix.Close(dirfd)
		return nil, -1, "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		unix.Close(dirfd)
		return nil, -1, "", fmt.Errorf("%s is not a regular file", abs)
	}
	if strict && (st.Uid != owner || uint64(st.Nlink) != 1) {
		unix.Close(fd)
		unix.Close(dirfd)
		return nil, -1, "", fmt.Errorf("%s has an unexpected owner or link count", abs)
	}
	return os.NewFile(uintptr(fd), abs), dirfd, base, nil
}

// walkDirs opens dir from "/" one component at a time without following symlinks.
func walkDirs(dir string, strict bool) (fd int, owner uint32, err error) {
	if !filepath.IsAbs(dir) {
		return -1, 0, fmt.Errorf("%s is not absolute", dir)
	}
	cur, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, 0, err
	}
	stats := make([]unix.Stat_t, 1)
	if err := unix.Fstat(cur, &stats[0]); err != nil {
		unix.Close(cur)
		return -1, 0, err
	}
	for _, comp := range strings.Split(strings.Trim(dir, "/"), "/") {
		if comp == "" {
			continue
		}
		next, err := unix.Openat(cur, comp, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(cur)
		if err != nil {
			return -1, 0, &fs.PathError{Op: "open", Path: dir, Err: err}
		}
		cur = next
		var st unix.Stat_t
		if err := unix.Fstat(cur, &st); err != nil {
			unix.Close(cur)
			return -1, 0, err
		}
		stats = append(stats, st)
	}
	owner = stats[len(stats)-1].Uid
	if strict {
		for _, st := range stats {
			sticky := st.Mode&unix.S_ISVTX != 0
			if st.Uid != 0 && st.Uid != owner {
				unix.Close(cur)
				return -1, 0, fmt.Errorf("%s: a parent directory has an unexpected owner", dir)
			}
			if st.Mode&0o022 != 0 && !(sticky && st.Uid == 0) {
				unix.Close(cur)
				return -1, 0, fmt.Errorf("%s: a parent directory is writable by others", dir)
			}
		}
	}
	return cur, owner, nil
}

func secureReadFile(path string, strict bool) ([]byte, error) {
	f, dirfd, _, err := secureOpen(path, os.O_RDONLY, strict)
	if err != nil {
		return nil, err
	}
	defer unix.Close(dirfd)
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSecureRead+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSecureRead {
		zero(b)
		return nil, errors.New("file is too large")
	}
	return b, nil
}

// secureShred zeroes the file through the opened descriptor and unlinks it with
// unlinkat relative to the parent directory descriptor. A missing file is not an error.
func secureShred(path string, strict bool) error {
	f, dirfd, base, err := secureOpen(path, os.O_WRONLY, strict)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(dirfd)
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		zeros := make([]byte, 32<<10)
		for left := fi.Size(); left > 0; {
			n := int64(len(zeros))
			if left < n {
				n = left
			}
			if _, err := f.Write(zeros[:n]); err != nil {
				break
			}
			left -= n
		}
		_ = f.Sync()
	}
	if err := unix.Unlinkat(dirfd, base, 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
