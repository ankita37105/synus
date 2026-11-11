package sysinfo

import "testing"

func TestParseCPUAndPct(t *testing.T) {
	a, ok := parseCPUStat("cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 1 1 1 1\n")
	if !ok || a.total != 1000 || a.idle != 800 {
		t.Fatalf("%+v %v", a, ok)
	}
	b, _ := parseCPUStat("cpu  200 0 200 800 100 0 0 0 0 0\n")
	// delta total 300, idle delta 100 => 66.7%
	if got := cpuPct(a, b); got != 66.7 {
		t.Fatalf("pct %v", got)
	}
	if cpuPct(b, b) != 0 || cpuPct(b, a) != 0 {
		t.Fatal("degenerate cases must be 0")
	}
	if _, ok := parseCPUStat("garbage"); ok {
		t.Fatal("should fail")
	}
}

func TestParseMeminfo(t *testing.T) {
	used, total, ok := parseMeminfo("MemTotal:        8192000 kB\nMemFree: 100 kB\nMemAvailable:    4096000 kB\n")
	if !ok || total != 8000 || used != 4000 {
		t.Fatalf("%d %d %v", used, total, ok)
	}
	if _, _, ok := parseMeminfo("MemTotal: 1 kB\n"); ok {
		t.Fatal("needs MemAvailable")
	}
}

func TestSamplerDoesNotPanic(t *testing.T) {
	var s Sampler
	_ = s.Sample()
	_ = s.Sample()
}
