// Package sysinfo samples CPU, memory and disk usage of the host.
package sysinfo

import (
	"strconv"
	"strings"
)

// Resources matches the hub's node.resources object.
type Resources struct {
	CPUPct      float64 `json:"cpu_pct"`
	MemUsedMB   int64   `json:"mem_used_mb"`
	MemTotalMB  int64   `json:"mem_total_mb"`
	DiskUsedGB  float64 `json:"disk_used_gb"`
	DiskTotalGB float64 `json:"disk_total_gb"`
}

// cpuTimes is the aggregate line of /proc/stat.
type cpuTimes struct{ idle, total uint64 }

// parseCPUStat reads the first "cpu " line of /proc/stat.
func parseCPUStat(s string) (cpuTimes, bool) {
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		var t cpuTimes
		for i, field := range f[1:] {
			n, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return cpuTimes{}, false
			}
			// Fields 8+ (guest, guest_nice) are already included in user/nice.
			if i < 8 {
				t.total += n
			}
			if i == 3 || i == 4 { // idle + iowait
				t.idle += n
			}
		}
		return t, true
	}
	return cpuTimes{}, false
}

func cpuPct(prev, cur cpuTimes) float64 {
	dt := cur.total - prev.total
	if cur.total < prev.total || dt == 0 {
		return 0
	}
	di := cur.idle - prev.idle
	if di > dt {
		di = dt
	}
	return round1(float64(dt-di) * 100 / float64(dt))
}

// parseMeminfo returns used and total MiB from /proc/meminfo content.
func parseMeminfo(s string) (usedMB, totalMB int64, ok bool) {
	var total, avail int64 = -1, -1
	for _, line := range strings.Split(s, "\n") {
		k, rest, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		kb, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "MemTotal":
			total = kb
		case "MemAvailable":
			avail = kb
		}
	}
	if total <= 0 || avail < 0 {
		return 0, 0, false
	}
	return (total - avail) / 1024, total / 1024, true
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }

const gb = 1024 * 1024 * 1024

func bytesToGB(b uint64) float64 { return round1(float64(b) / gb) }
