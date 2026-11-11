//go:build unix

package delegate

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Listen creates the unix socket. Security model:
//   - the directory is 0700 (owner only), or 0750 with the configured group;
//   - the socket is 0600, or 0660 with the group (never world accessible);
//   - every connection is additionally checked with SO_PEERCRED (Linux): only the uid
//     running link and the agent user are served, whatever the file modes say.
func Listen(o ListenOptions) (*Listening, error) {
	if o.Path == "" {
		return nil, errors.New("no socket path")
	}
	dir := filepath.Dir(o.Path)
	gid, haveGroup := -1, false
	if o.Group != "" {
		g, err := user.LookupGroup(o.Group)
		if err != nil {
			return nil, fmt.Errorf("group %q: %w", o.Group, err)
		}
		gid, _ = strconv.Atoi(g.Gid)
		haveGroup = true
	} else if o.GroupFromPath != "" {
		if fi, err := os.Stat(o.GroupFromPath); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				gid, haveGroup = int(st.Gid), true
			}
		}
	}
	dirMode, sockMode := os.FileMode(0o700), os.FileMode(0o600)
	if haveGroup {
		dirMode, sockMode = 0o750, 0o660
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, err
	}
	res := &Listening{}
	// Only touch the directory when we own it (systemd RuntimeDirectory, or one we just made).
	if fi, err := os.Stat(dir); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) == os.Getuid() {
			if haveGroup {
				if err := os.Chown(dir, -1, gid); err != nil {
					res.Warning = "cannot give the socket directory to the agent group: " + err.Error()
				}
			}
			_ = os.Chmod(dir, dirMode)
		}
	}
	// Remove a stale socket; refuse to clobber anything else or a live daemon.
	if fi, err := os.Lstat(o.Path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", o.Path)
		}
		if c, err := net.DialTimeout("unix", o.Path, time.Second); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("another synus-link is already listening on %s", o.Path)
		}
		_ = os.Remove(o.Path)
	}
	ln, err := net.Listen("unix", o.Path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(o.Path, sockMode); err != nil {
		_ = ln.Close()
		return nil, err
	}
	if haveGroup {
		if err := os.Chown(o.Path, -1, gid); err != nil {
			res.Warning = "cannot give the socket to the agent group: " + err.Error()
		}
	}
	allowed := map[int]bool{os.Getuid(): true}
	if o.AgentUser != "" {
		if u, err := user.Lookup(o.AgentUser); err == nil {
			if id, err := strconv.Atoi(u.Uid); err == nil {
				allowed[id] = true
			}
		}
	}
	if len(allowed) > 1 && !haveGroup {
		res.Warning = "the agent user cannot reach the socket: no shared group configured (SYNUS_SOCK_GROUP)"
	}
	res.Listener = ln
	res.Auth = AuthFor(allowed, peerUID)
	return res, nil
}

// Cleanup removes the socket file.
func Cleanup(path string) { _ = os.Remove(path) }
