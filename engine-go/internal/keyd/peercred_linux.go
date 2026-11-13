//go:build linux

package keyd

import (
	"fmt"
	"net"
	"syscall"
)

// PeerUIDCheck returns a ConnAuth.CheckPeer that accepts only connections
// whose SO_PEERCRED uid is one of uids (KEYD.md section 1).
func PeerUIDCheck(uids ...uint32) func(net.Conn) error {
	return func(c net.Conn) error {
		uc, ok := c.(*net.UnixConn)
		if !ok {
			return fmt.Errorf("not a unix connection")
		}
		raw, err := uc.SyscallConn()
		if err != nil {
			return err
		}
		var cred *syscall.Ucred
		var cerr error
		if err := raw.Control(func(fd uintptr) {
			cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		}); err != nil {
			return err
		}
		if cerr != nil {
			return cerr
		}
		for _, u := range uids {
			if cred.Uid == u {
				return nil
			}
		}
		return fmt.Errorf("peer uid %d is not allowed", cred.Uid)
	}
}
