//go:build !linux

package tools

import "os/exec"

// prepareWorker has nothing to add outside Linux; the parent still kills the
// worker on timeout.
func prepareWorker(*exec.Cmd) {}

// setWorkerRlimits is Linux only; elsewhere the memory watchdog and the
// parent's timeout bound the worker.
func setWorkerRlimits() {}
