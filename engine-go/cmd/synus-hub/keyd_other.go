//go:build !linux

package main

import (
	"os/exec"
	"syscall"
)

func sysProcAttr() *syscall.SysProcAttr { return nil }

func hardenProcess() {}

func lockMemory([]byte) {}

// rootPhase: the uid split is Linux-only.
func rootPhase(Config) {}

func runSupervisor() int { return 1 }

var _ = exec.Command
