//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	modPsapi   = syscall.NewLazyDLL("psapi.dll")
	procGetPMI = modPsapi.NewProc("GetProcessMemoryInfo")
	modK32     = syscall.NewLazyDLL("kernel32.dll")
	procGetHC  = modK32.NewProc("GetProcessHandleCount")
)

type procMemCounters struct {
	cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type procHandle syscall.Handle

func openProc(pid int) (procHandle, error) {
	h, err := syscall.OpenProcess(0x0400|0x0010, false, uint32(pid)) // QUERY_INFORMATION | VM_READ
	return procHandle(h), err
}

func closeProc(h procHandle) { _ = syscall.CloseHandle(syscall.Handle(h)) }

func ftDur(f syscall.Filetime) time.Duration {
	return time.Duration(uint64(f.HighDateTime)<<32|uint64(f.LowDateTime)) * 100
}

// readProc returns cumulative CPU time, resident set bytes and open handle count.
func readProc(h procHandle) (cpu time.Duration, rss uint64, handles uint32) {
	var c, e, k, u syscall.Filetime
	if err := syscall.GetProcessTimes(syscall.Handle(h), &c, &e, &k, &u); err == nil {
		cpu = ftDur(k) + ftDur(u)
	}
	var m procMemCounters
	m.cb = uint32(unsafe.Sizeof(m))
	if r, _, _ := procGetPMI.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); r != 0 {
		rss = uint64(m.WorkingSetSize)
	}
	var hc uint32
	if r, _, _ := procGetHC.Call(uintptr(h), uintptr(unsafe.Pointer(&hc))); r != 0 {
		handles = hc
	}
	return
}
