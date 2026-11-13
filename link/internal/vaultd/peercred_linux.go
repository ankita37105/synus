//go:build linux

package vaultd

import (
	"errors"
	"net"
	"syscall"
)

// peerCreds returns the uid and pid of the process on the other end (SO_PEERCRED).
func peerCreds(c net.Conn) (Peer, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return Peer{}, errors.New("not a unix connection")
	}
	sc, err := uc.SyscallConn()
	if err != nil {
		return Peer{}, err
	}
	var cred *syscall.Ucred
	var gerr error
	if err := sc.Control(func(fd uintptr) {
		cred, gerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return Peer{}, err
	}
	if gerr != nil {
		return Peer{}, gerr
	}
	return Peer{UID: int(cred.Uid), PID: int(cred.Pid)}, nil
}
