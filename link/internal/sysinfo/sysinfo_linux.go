//go:build linux

package sysinfo

import (
	"os"
	"sync"
	"syscall"
)

// Sampler keeps the previous CPU counters so each Sample reports usage since the last one.
type Sampler struct {
	mu   sync.Mutex
	prev cpuTimes
	have bool
	Path string // filesystem path whose usage is reported; defaults to "/"
}

// Sample reads /proc and statfs.
func (s *Sampler) Sample() Resources {
	var r Resources
	if b, err := os.ReadFile("/proc/stat"); err == nil {
		if cur, ok := parseCPUStat(string(b)); ok {
			s.mu.Lock()
			if s.have {
				r.CPUPct = cpuPct(s.prev, cur)
			}
			s.prev, s.have = cur, true
			s.mu.Unlock()
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		if used, total, ok := parseMeminfo(string(b)); ok {
			r.MemUsedMB, r.MemTotalMB = used, total
		}
	}
	path := s.Path
	if path == "" {
		path = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err == nil {
		bs := uint64(st.Bsize)
		total := uint64(st.Blocks) * bs
		r.DiskTotalGB = bytesToGB(total)
		r.DiskUsedGB = bytesToGB(total - uint64(st.Bfree)*bs)
	}
	return r
}
