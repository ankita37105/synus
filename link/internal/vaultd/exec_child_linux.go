//go:build linux

package vaultd

import (
	"errors"
	"os"
	"syscall"
)

// execChildPeerCheck refuses a connection from the account the command would run as (the agent). The socket
// mode already keeps the agent out (root:synus-vault 0660, agent not in that group); this is the second lock
// if someone loosens it.
func execChildPeerCheck(f *os.File) error {
	uc, err := syscall.GetsockoptUcred(int(f.Fd()), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	if err != nil {
		return errors.New("stdin is not a socket with peer credentials")
	}
	if int(uc.Uid) == os.Geteuid() {
		return errors.New("refusing a request from the account the command would run as")
	}
	return nil
}
