package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- build ----------

func goBin() string {
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(`C:\Program Files\Go\bin\go.exe`); err == nil {
			return `C:\Program Files\Go\bin\go.exe`
		}
	}
	return "go"
}

func goEnv() []string {
	env := os.Environ()
	if runtime.GOOS == "windows" {
		env = append(env, `PATH=C:\Program Files\Go\bin;`+os.Getenv("PATH"))
	}
	return append(env, "CGO_ENABLED=1")
}

// buildHub compiles synus-hub fresh from the engine-go tree (other agents are
// editing it, so a broken tree is retried). With pprof it injects a tiny
// debug listener through `go build -overlay`, leaving engine-go untouched.
func buildHub(repo, out, overlaySrc string, pprof bool, retries int) error {
	args := []string{"build", "-tags", "sqlite_fts5", "-o", out}
	if pprof {
		abs, _ := filepath.Abs(overlaySrc)
		target := filepath.Join(repo, "cmd", "synus-hub", "zz_pprof.go")
		ov := map[string]map[string]string{"Replace": {target: abs}}
		b, _ := json.Marshal(ov)
		ovPath := out + ".overlay.json"
		if err := os.WriteFile(ovPath, b, 0o600); err != nil {
			return err
		}
		args = append(args, "-overlay", ovPath)
	}
	args = append(args, "./cmd/synus-hub")
	var last error
	for i := 1; i <= retries; i++ {
		cmd := exec.Command(goBin(), args...)
		cmd.Dir = repo
		cmd.Env = goEnv()
		o, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		last = fmt.Errorf("go build failed (attempt %d/%d): %v\n%s", i, retries, err, tail(string(o), 1500))
		fmt.Println(last)
		if i < retries {
			time.Sleep(20 * time.Second)
		}
	}
	return last
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// ---------- run ----------

type Hub struct {
	cmd     *exec.Cmd
	Base    string // http://127.0.0.1:port
	WSBase  string
	Pprof   string // host:port or ""
	LogPath string
	DataDir string
	BinPath string
	proc    procHandle
	haveP   bool
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// cleanEnv drops anything that could point the child hub at a real backend.
var useMinPath = true

func cleanEnv() []string {
	_, minOK := minimalPath()
	minOK = minOK && useMinPath
	var out []string
	for _, kv := range os.Environ() {
		k := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		if strings.HasPrefix(k, "SYNUS_") || strings.HasPrefix(k, "NX_") || strings.HasPrefix(k, "COOLIFY_") ||
			k == "DATABASE_URL" || k == "VALKEY_URL" || k == "REDIS_URL" || (minOK && k == "PATH") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func startHub(bin, workDir string, pprof bool) (*Hub, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	h := &Hub{BinPath: bin, DataDir: filepath.Join(workDir, "data"), LogPath: filepath.Join(workDir, "hub.log")}
	h.Base = fmt.Sprintf("http://127.0.0.1:%d", port)
	h.WSBase = fmt.Sprintf("ws://127.0.0.1:%d", port)
	if err := os.MkdirAll(h.DataDir, 0o700); err != nil {
		return nil, err
	}
	script := filepath.Join(workDir, "install.sh")
	_ = os.WriteFile(script, []byte("#!/bin/sh\n# stub installer for load test\nHUB=__SYNUS_HUB_URL__\n"), 0o600)
	sec := make([]byte, 32)
	_, _ = rand.Read(sec)
	env := append(cleanEnv(),
		"SYNUS_DATA_DIR="+h.DataDir,
		fmt.Sprintf("SYNUS_ADDR=127.0.0.1:%d", port),
		"SYNUS_TOKEN_SECRET="+base64.StdEncoding.EncodeToString(sec),
		// Lets each virtual client present its own X-Forwarded-For so the per-IP
		// limiters (login 10/15min, node register 30/10min) do not collapse the
		// whole run into one IP. Production runs behind Traefik with this set too.
		"SYNUS_TRUST_PROXY=1",
		"SYNUS_PUBLIC_URL="+h.Base,
		"SYNUS_INSTALL_SCRIPT="+script,
		"SQLITE_VEC_PATH=",
	)
	if mp, ok := minimalPath(); ok && useMinPath {
		env = append(env, "PATH="+mp)
	}
	if pprof {
		pp, _ := freePort()
		h.Pprof = fmt.Sprintf("127.0.0.1:%d", pp)
		env = append(env, "SYNUS_PPROF_ADDR="+h.Pprof)
	}
	lf, err := os.Create(h.LogPath)
	if err != nil {
		return nil, err
	}
	h.cmd = exec.Command(bin)
	h.cmd.Env = env
	h.cmd.Dir = workDir
	h.cmd.Stdout, h.cmd.Stderr = lf, lf
	if err := h.cmd.Start(); err != nil {
		return nil, err
	}
	if p, err := openProc(h.cmd.Process.Pid); err == nil {
		h.proc, h.haveP = p, true
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(h.Base + "/api/health")
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return h, nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	h.Stop()
	return nil, fmt.Errorf("hub did not become healthy; see %s", h.LogPath)
}

func (h *Hub) Stop() {
	if h == nil || h.cmd == nil || h.cmd.Process == nil {
		return
	}
	if h.haveP {
		closeProc(h.proc)
	}
	_ = h.cmd.Process.Kill()
	_, _ = h.cmd.Process.Wait()
}

// LogProblems counts suspicious lines in the hub log.
func (h *Hub) LogProblems() map[string]int {
	out := map[string]int{}
	f, err := os.Open(h.LogPath)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		l := strings.ToLower(sc.Text())
		switch {
		case strings.Contains(l, "panic"):
			out["panic"]++
		case strings.Contains(l, "database is locked"), strings.Contains(l, "sqlite_busy"):
			out["sqlite busy/locked"]++
		case strings.Contains(l, "ended:"):
			out["ws ended with error"]++
		case strings.Contains(l, "dropped"):
			out["dropped"]++
		case strings.Contains(l, "error"):
			out["other error lines"]++
		}
	}
	return out
}

// ---------- resource sampler ----------

type PhaseRes struct {
	Phase      string  `json:"phase"`
	Seconds    float64 `json:"seconds"`
	CPUAvgPct  float64 `json:"cpu_avg_pct_of_1core"`
	CPUMaxPct  float64 `json:"cpu_max_pct_of_1core"`
	RSSMaxMB   float64 `json:"rss_max_mb"`
	RSSEndMB   float64 `json:"rss_end_mb"`
	HandlesMax uint32  `json:"handles_max"`
	cpuSum     float64
	n          int
}

type Sampler struct {
	h     *Hub
	phase atomic.Value
	mu    sync.Mutex
	res   map[string]*PhaseRes
	order []string
	stop  chan struct{}
	wg    sync.WaitGroup
}

func NewSampler(h *Hub) *Sampler {
	s := &Sampler{h: h, res: map[string]*PhaseRes{}, stop: make(chan struct{})}
	s.phase.Store("setup")
	if h != nil && h.haveP {
		s.wg.Add(1)
		go s.loop()
	}
	return s
}

func (s *Sampler) SetPhase(p string) { s.phase.Store(p) }

func (s *Sampler) loop() {
	defer s.wg.Done()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	prevCPU, _, _ := readProc(s.h.proc)
	prev := time.Now()
	for {
		select {
		case <-s.stop:
			return
		case now := <-t.C:
			cpu, rss, hc := readProc(s.h.proc)
			wall := now.Sub(prev).Seconds()
			pctCPU := 0.0
			if wall > 0 {
				pctCPU = (cpu - prevCPU).Seconds() / wall * 100
			}
			prevCPU, prev = cpu, now
			p := s.phase.Load().(string)
			s.mu.Lock()
			r := s.res[p]
			if r == nil {
				r = &PhaseRes{Phase: p}
				s.res[p] = r
				s.order = append(s.order, p)
			}
			r.n++
			r.Seconds += wall
			r.cpuSum += pctCPU
			if pctCPU > r.CPUMaxPct {
				r.CPUMaxPct = pctCPU
			}
			mb := float64(rss) / (1 << 20)
			if mb > r.RSSMaxMB {
				r.RSSMaxMB = mb
			}
			r.RSSEndMB = mb
			if hc > r.HandlesMax {
				r.HandlesMax = hc
			}
			s.mu.Unlock()
		}
	}
}

func (s *Sampler) Results() []PhaseRes {
	close(s.stop)
	s.wg.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []PhaseRes
	for _, p := range s.order {
		r := *s.res[p]
		if r.n > 0 {
			r.CPUAvgPct = r.cpuSum / float64(r.n)
		}
		out = append(out, r)
	}
	return out
}

// minimalPath returns a short PATH for the child hub on Windows. The hub's
// SQLite ConnectHook probes 8 sqlite-vec library names with LoadLibrary on
// every new connection (see store.registerDriver); with a long developer PATH
// each failed probe costs ~1.4s of CPU on Windows, which would drown every
// other measurement. A short PATH keeps the probe (still a real finding) but
// bounded. On Linux the same probes are cheap dlopen misses.
func minimalPath() (string, bool) {
	if runtime.GOOS != "windows" {
		return "", false
	}
	p := `C:\Windows\System32;C:\Windows`
	if gcc, err := exec.LookPath("gcc"); err == nil {
		p += ";" + filepath.Dir(gcc)
	}
	return p, true
}
