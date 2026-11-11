//go:build !windows

package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

type procHandle int

func openProc(pid int) (procHandle, error) { return procHandle(pid), nil }
func closeProc(procHandle)                 {}

func readProc(h procHandle) (cpu time.Duration, rss uint64, handles uint32) {
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", int(h))); err == nil {
		s := string(b)
		if i := strings.LastIndexByte(s, ')'); i > 0 {
			f := strings.Fields(s[i+2:])
			if len(f) > 13 {
				var ut, st int64
				fmt.Sscan(f[11], &ut)
				fmt.Sscan(f[12], &st)
				cpu = time.Duration(ut+st) * 10 * time.Millisecond
			}
		}
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", int(h))); err == nil {
		var a, r uint64
		fmt.Sscan(string(b), &a, &r)
		rss = r * 4096
	}
	if d, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", int(h))); err == nil {
		handles = uint32(len(d))
	}
	return
}
