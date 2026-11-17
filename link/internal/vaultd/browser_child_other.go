//go:build !linux

package vaultd

import (
	"os/exec"
	"syscall"
)

func browserSysProcAttr() *syscall.SysProcAttr { return nil }

func killBrowser(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
