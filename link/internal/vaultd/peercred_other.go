//go:build !linux

package vaultd

import (
	"errors"
	"net"
)

// peerCreds is Linux-only: elsewhere every peer is refused (tests inject Server.PeerFn).
func peerCreds(net.Conn) (Peer, error) {
	return Peer{}, errors.New("peer credentials are only available on Linux")
}
