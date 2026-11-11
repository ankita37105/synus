package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

type opStat struct {
	lat      []time.Duration
	errs     int
	errKinds map[string]int
	first    time.Time
	last     time.Time
}

// Recorder collects latency samples + errors per named operation.
type Recorder struct {
	mu  sync.Mutex
	ops map[string]*opStat
}

func NewRecorder() *Recorder { return &Recorder{ops: map[string]*opStat{}} }

// Add records one sample. errKind == "" means success (latency is recorded);
// failures count towards the error rate and their latency is kept out of the
// percentiles (a fast 429 would otherwise flatter the numbers).
func (r *Recorder) Add(op string, d time.Duration, errKind string) {
	now := time.Now()
	r.mu.Lock()
	s := r.ops[op]
	if s == nil {
		s = &opStat{errKinds: map[string]int{}, first: now}
		r.ops[op] = s
	}
	s.last = now
	if errKind != "" {
		s.errs++
		s.errKinds[errKind]++
	} else {
		s.lat = append(s.lat, d)
	}
	r.mu.Unlock()
}

type OpSummary struct {
	Op       string         `json:"op"`
	OK       int            `json:"ok"`
	Errors   int            `json:"errors"`
	ErrPct   float64        `json:"err_pct"`
	P50ms    float64        `json:"p50_ms"`
	P95ms    float64        `json:"p95_ms"`
	P99ms    float64        `json:"p99_ms"`
	MaxMs    float64        `json:"max_ms"`
	MeanMs   float64        `json:"mean_ms"`
	RPS      float64        `json:"rps"`
	ErrKinds map[string]int `json:"err_kinds,omitempty"`
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func pct(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	i := int(float64(len(sorted))*p+0.5) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(sorted) {
		i = len(sorted) - 1
	}
	return sorted[i]
}

func (r *Recorder) Summaries() []OpSummary {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []OpSummary
	for name, s := range r.ops {
		l := append([]time.Duration(nil), s.lat...)
		sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
		var sum time.Duration
		for _, d := range l {
			sum += d
		}
		o := OpSummary{Op: name, OK: len(l), Errors: s.errs}
		tot := len(l) + s.errs
		if tot > 0 {
			o.ErrPct = 100 * float64(s.errs) / float64(tot)
		}
		if len(l) > 0 {
			o.P50ms, o.P95ms, o.P99ms, o.MaxMs = ms(pct(l, .50)), ms(pct(l, .95)), ms(pct(l, .99)), ms(l[len(l)-1])
			o.MeanMs = ms(sum) / float64(len(l))
		}
		if span := s.last.Sub(s.first).Seconds(); span > 0 {
			o.RPS = float64(tot) / span
		}
		if len(s.errKinds) > 0 {
			o.ErrKinds = map[string]int{}
			for k, v := range s.errKinds {
				o.ErrKinds[k] = v
			}
		}
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Op < out[j].Op })
	return out
}

func printTable(rows []OpSummary, filter func(string) bool) {
	fmt.Printf("%-44s %7s %6s %7s %9s %9s %9s %9s %8s\n", "operation", "ok", "err", "err%", "p50 ms", "p95 ms", "p99 ms", "max ms", "rps")
	for _, o := range rows {
		if filter != nil && !filter(o.Op) {
			continue
		}
		fmt.Printf("%-44s %7d %6d %6.1f%% %9.1f %9.1f %9.1f %9.1f %8.1f\n", o.Op, o.OK, o.Errors, o.ErrPct, o.P50ms, o.P95ms, o.P99ms, o.MaxMs, o.RPS)
		if len(o.ErrKinds) > 0 {
			var parts []string
			for k, v := range o.ErrKinds {
				parts = append(parts, fmt.Sprintf("%s x%d", k, v))
			}
			sort.Strings(parts)
			fmt.Printf("    errors: %s\n", strings.Join(parts, "; "))
		}
	}
}
