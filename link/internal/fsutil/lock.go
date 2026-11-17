package fsutil

import (
	"os"
	"sync"
)

var pathLocks sync.Map // path -> *sync.Mutex

// LockPath serializes read-modify-write cycles on one file: an in-process mutex per path plus,
// on Unix, an advisory flock on "<path>.lock" so separate processes (the link and its job
// applier) cannot lose each other's updates. The returned func releases both.
func LockPath(path string) func() {
	m, _ := pathLocks.LoadOrStore(path, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return mu.Unlock
	}
	if err := flock(f); err != nil {
		f.Close()
		return mu.Unlock
	}
	return func() {
		_ = funlock(f)
		f.Close()
		mu.Unlock()
	}
}
