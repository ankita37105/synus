//go:build !linux

package vaultd

import (
	"errors"
	"os"
)

func execChildPeerCheck(*os.File) error {
	return errors.New("exec-child is only supported on Linux")
}
