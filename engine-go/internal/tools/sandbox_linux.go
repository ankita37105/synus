package tools

import (
	"os/exec"
	"syscall"
)

// prepareWorker kills the worker if the hub dies first.
func prepareWorker(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

// setWorkerRlimits applies hard kernel limits to the worker process itself:
// RLIMIT_DATA bounds the heap (a single huge allocation fails with a fatal
// out-of-memory error, which only kills the worker), RLIMIT_CPU bounds CPU
// time, RLIMIT_FSIZE bounds the temporary files excelize may write.
func setWorkerRlimits() {
	set := func(res int, v uint64) {
		_ = syscall.Setrlimit(res, &syscall.Rlimit{Cur: v, Max: v})
	}
	set(syscall.RLIMIT_DATA, workerDataLimit)
	set(syscall.RLIMIT_CPU, 30)
	set(syscall.RLIMIT_FSIZE, workerTmpLimit)
}
