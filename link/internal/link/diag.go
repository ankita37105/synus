package link

// Diagnostics: redacted journal tails (agent, link, apply), preflight, release
// and system facts (diagnostics frame), an agent restart from the panel
// (restart_agent frame) and the agent health reported in hello/resources.
//
// Journals are read with journalctl as the synus-link user, which the installer
// puts in the systemd-journal group (so no root helper is needed). The install
// log (/var/log/synus-install.log) is root-only and is deliberately not read.
// Everything returned is redacted and size-capped; nothing here logs content.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/config"
	"github.com/synus/link/internal/sysinfo"
)

// Diagnostic section names.
const (
	diagAgent     = "agent"
	diagLink      = "link"
	diagApply     = "apply"
	diagPreflight = "preflight"
	diagRelease   = "release"
	diagVersions  = "versions"
	diagSystem    = "system"
)

var diagAllSections = []string{diagAgent, diagLink, diagApply, diagPreflight, diagRelease, diagVersions, diagSystem}

var diagUnits = map[string]string{
	diagAgent: "synus-agent.service",
	diagLink:  "synus-link.service",
	diagApply: "synus-apply.service",
}

const (
	diagDefaultLines = 200
	diagMaxLines     = 1000
	diagSectionCap   = 64 << 10  // bytes kept per section (the newest part)
	diagTotalCap     = 256 << 10 // bytes across all sections
	diagCmdTimeout   = 20 * time.Second
	healthTTL        = 10 * time.Second
	healthTimeout    = 2 * time.Second
)

// Swappable for tests.
var (
	// journalCmd returns the last n lines of a unit's journal.
	journalCmd = func(ctx context.Context, unit string, n int) ([]byte, error) {
		return runLimited(ctx, "journalctl", "-u", unit, "-n", fmt.Sprint(n), "--no-pager", "-o", "short-iso")
	}
	// preflightCmd runs preflight.sh --json.
	preflightCmd = func(ctx context.Context, script, installDir string) ([]byte, error) {
		return runLimited(ctx, "bash", script, "--json", "--install-dir", installDir)
	}
	diagNow = time.Now
)

// runLimited runs a command and returns its stdout (stderr when stdout is empty), bounded.
func runLimited(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, diagCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &limitWriter{w: &out, max: 4 << 20}
	cmd.Stderr = &limitWriter{w: &errb, max: 8 << 10}
	err := cmd.Run()
	if err != nil && out.Len() == 0 {
		return errb.Bytes(), err
	}
	return out.Bytes(), err
}

type limitWriter struct {
	w   *bytes.Buffer
	max int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if room := l.max - l.w.Len(); room > 0 {
		if len(p) > room {
			l.w.Write(p[:room])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil // discard the rest, never block the child
}

// ---- redaction ----

var redactors = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), "[redacted private key]"},
	{regexp.MustCompile(`(?i)\b(authorization|proxy-authorization)(["']?\s*[:=]\s*["']?)(?:bearer|basic|token)?\s*[^\s"',;]+`), "${1}${2}[redacted]"},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`), "Bearer [redacted]"},
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:api[_-]?key|apikey|token|secret|passw(?:or)?d|passwd|credential|private[_-]?key)[A-Za-z0-9_.-]*["']?\s*[:=]\s*["']?)[^\s"',;&}]+`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)([?&](?:key|token|access_token|api_key|apikey|secret|password|sig|signature)=)[^&\s"']+`), "${1}[redacted]"},
	{regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^\s/@:]+:[^\s/@]+@`), "${1}[redacted]@"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}\b`), "[redacted jwt]"},
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}\b`), "[redacted key]"},
	{regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr|github_pat|xox[abprs]|glpat|AIza|AKIA|ASIA)[A-Za-z0-9_-]{12,}\b`), "[redacted key]"},
	{regexp.MustCompile(`\b\d{6,}:[A-Za-z0-9_-]{30,}\b`), "[redacted bot token]"},
	{regexp.MustCompile(`\b[A-Fa-f0-9]{40,}\b`), "[redacted hex]"},
	{regexp.MustCompile(`[A-Za-z0-9+/_-]{48,}={0,2}`), "[redacted blob]"},
}

// redactDiag masks credentials in text. It is deliberately aggressive: a log
// line that loses a harmless long id is better than one that leaks a key.
func redactDiag(s string) string {
	for _, r := range redactors {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

// capTail keeps the newest max bytes of s, cutting at a line boundary.
func capTail(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	if max < 0 {
		max = 0
	}
	s = s[len(s)-max:]
	if i := strings.IndexByte(s, '\n'); i >= 0 && i < len(s)-1 {
		s = s[i+1:]
	}
	return "[... older output cut ...]\n" + s, true
}

// ---- diagnostics frame ----

// diagCaps lists the capabilities built in this file (CapDiagnostics).
func diagCaps() []string { return []string{CapDiagnostics} }

func (h *Handler) diagPaths() config.Paths {
	p, err := config.FromEnv()
	if err != nil {
		p = config.Paths{}
	}
	if os.Getenv("SYNUS_HOME") == "" && h.Home != "" {
		p.Home = h.Home
	}
	return p
}

func (h *Handler) handleDiagnostics(f Frame) {
	var d DiagnosticsData
	if len(f.Data) > 0 {
		if err := json.Unmarshal(f.Data, &d); err != nil {
			h.ack(f, errors.New("invalid diagnostics request"), map[string]any{"code": CodeNotAllowed})
			return
		}
	}
	want := d.Sections
	if len(want) == 0 {
		want = diagAllSections
	}
	lines := d.Lines
	if lines <= 0 {
		lines = diagDefaultLines
	}
	if lines > diagMaxLines {
		lines = diagMaxLines
	}
	seen := map[string]bool{}
	var names []string
	for _, s := range want {
		s = strings.ToLower(strings.TrimSpace(s))
		if seen[s] {
			continue
		}
		known := false
		for _, k := range diagAllSections {
			known = known || k == s
		}
		if !known {
			h.ack(f, errors.New("unknown diagnostics section"), map[string]any{"code": CodeNotAllowed})
			return
		}
		seen[s] = true
		names = append(names, s)
	}
	sections, truncated := h.collectDiag(h.base(), names, lines)
	extra := map[string]any{"sections": sections, "collected_at": diagNow().UTC().Format(time.RFC3339)}
	if len(truncated) > 0 {
		extra["truncated"] = truncated
	}
	h.ack(f, nil, extra)
}

// collectDiag builds the requested sections, redacted and capped. It returns the
// names of sections that were cut.
func (h *Handler) collectDiag(ctx context.Context, names []string, lines int) (map[string]string, []string) {
	paths := h.diagPaths()
	out := make(map[string]string, len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			var text string
			switch name {
			case diagAgent, diagLink, diagApply:
				text = journalSection(ctx, diagUnits[name], lines)
			case diagPreflight:
				text = preflightSection(ctx, paths)
			case diagRelease:
				text = releaseSection(paths)
			case diagVersions:
				text = h.versionsSection()
			case diagSystem:
				text = systemSection()
			}
			mu.Lock()
			out[name] = text
			mu.Unlock()
		}(name)
	}
	wg.Wait()

	var truncated []string
	ordered := append([]string(nil), names...)
	sort.Strings(ordered)
	total := 0
	for _, name := range ordered {
		text, cut := capTail(redactDiag(out[name]), diagSectionCap)
		if room := diagTotalCap - total; len(text) > room {
			text, _ = capTail(text, room)
			cut = true
		}
		total += len(text)
		out[name] = text
		if cut {
			truncated = append(truncated, name)
		}
	}
	return out, truncated
}

func journalSection(ctx context.Context, unit string, n int) string {
	b, err := journalCmd(ctx, unit, n)
	text := strings.TrimRight(string(b), "\n")
	if err != nil {
		note := "[journal unavailable for " + unit + ": " + shortErr(err) + "]"
		if text != "" {
			return note + "\n" + text
		}
		return note
	}
	if text == "" {
		return "[no journal entries for " + unit + "]"
	}
	return text
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func preflightSection(ctx context.Context, p config.Paths) string {
	var script string
	for _, c := range []string{"/etc/synus/preflight.sh", filepath.Join(p.Home, "scripts", "synus", "preflight.sh")} {
		if fi, err := os.Stat(c); err == nil && fi.Mode().IsRegular() {
			script = c
			break
		}
	}
	if script == "" {
		return "[preflight.sh not found on this node]"
	}
	b, err := preflightCmd(ctx, script, p.Home)
	text := strings.TrimSpace(string(b))
	if text == "" && err != nil {
		return "[preflight failed to run: " + shortErr(err) + "]"
	}
	// A failing check also exits non-zero; the JSON still describes it.
	var v any
	if json.Unmarshal([]byte(text), &v) == nil {
		if pretty, perr := json.MarshalIndent(v, "", "  "); perr == nil {
			return string(pretty)
		}
	}
	return text
}

func releaseSection(p config.Paths) string {
	b, err := os.ReadFile(p.ReleaseFile())
	if errors.Is(err, os.ErrNotExist) {
		return "[no release.json yet]"
	}
	if err != nil {
		return "[release.json unreadable: " + shortErr(err) + "]"
	}
	return strings.TrimSpace(string(b))
}

func (h *Handler) versionsSection() string {
	agent := ""
	if h.AgentVersion != nil {
		agent = h.AgentVersion()
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "link: %s\nagent: %s\n", orUnknown(h.LinkVersion), orUnknown(agent))
	if h.FailedVersion != nil {
		if v := h.FailedVersion("agent"); v != "" {
			fmt.Fprintf(&sb, "failed agent version: %s\n", v)
		}
		if v := h.FailedVersion("link"); v != "" {
			fmt.Fprintf(&sb, "failed link version: %s\n", v)
		}
	}
	fmt.Fprintf(&sb, "platform: %s/%s\ngo: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	return strings.TrimRight(sb.String(), "\n")
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func systemSection() string {
	r := (&sysinfo.Sampler{}).Sample()
	var sb strings.Builder
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "PRETTY_NAME=") {
				fmt.Fprintf(&sb, "os: %s\n", strings.Trim(strings.TrimPrefix(l, "PRETTY_NAME="), `"`))
			}
		}
	}
	if r.MemTotalMB > 0 {
		fmt.Fprintf(&sb, "ram: %d / %d MB used\n", r.MemUsedMB, r.MemTotalMB)
	}
	if r.DiskTotalGB > 0 {
		fmt.Fprintf(&sb, "disk: %.1f / %.1f GB used\n", r.DiskUsedGB, r.DiskTotalGB)
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			fmt.Fprintf(&sb, "uptime_seconds: %s\n", f[0])
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fmt.Fprintf(&sb, "loadavg: %s\n", strings.TrimSpace(string(b)))
	}
	if sb.Len() == 0 {
		return "[system facts unavailable on this platform]"
	}
	return strings.TrimRight(sb.String(), "\n")
}

// ---- restart_agent ----

// handleRestartAgent restarts synus-agent. While a task runs it is deferred
// (acked deferred:true; done once the node is idle) unless force is set.
func (h *Handler) handleRestartAgent(f Frame) {
	var d RestartAgentData
	if len(f.Data) > 0 {
		_ = json.Unmarshal(f.Data, &d)
	}
	if h.Services == nil {
		h.ackNotImplemented(f)
		return
	}
	h.mu.Lock()
	if h.restarting {
		h.mu.Unlock()
		h.ack(f, errors.New("a restart is already in progress"), map[string]any{"code": CodeBusy})
		return
	}
	if h.busyLocked() > 0 && !d.Force {
		h.restartPending = true
		h.mu.Unlock()
		h.armRestartDrain() // drain.go
		h.Log.Info("agent restart deferred until the running task ends")
		h.ack(f, nil, map[string]any{"deferred": true})
		return
	}
	h.restarting = true
	h.mu.Unlock()

	err := h.Services.RestartAgent(h.base())
	h.mu.Lock()
	h.restarting = false
	if err == nil {
		// This restart already loads any pending key/config change.
		h.restartPending = false
	}
	h.mu.Unlock()
	healthCache.reset()
	if err != nil {
		h.Log.Warn("restart_agent failed", "error", err)
		h.ack(f, errors.New("the agent did not restart"), nil)
		return
	}
	h.Log.Info("agent restarted from the panel", "force", d.Force)
	h.ack(f, nil, map[string]any{"restarted": true})
	h.watchAgentHealth()
	h.resumeAllParked()
	h.maybeRestartAgent()
}

// ---- agent health ----

type agentHealthCache struct {
	mu sync.Mutex
	at time.Time
	v  AgentHealth
}

func (c *agentHealthCache) reset() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

var healthCache agentHealthCache

// agentHealth is the agent part of hello.resources and the resources frame:
// a short /health probe (cached for a few seconds) plus the pid when reachable.
func (h *Handler) agentHealth() AgentHealth {
	if h.Agent == nil {
		return AgentHealth{}
	}
	healthCache.mu.Lock()
	if !healthCache.at.IsZero() && time.Since(healthCache.at) < healthTTL {
		v := healthCache.v
		healthCache.mu.Unlock()
		return v
	}
	healthCache.mu.Unlock()

	ctx, cancel := context.WithTimeout(h.base(), healthTimeout)
	defer cancel()
	var v AgentHealth
	ok := true
	if err := h.Agent.Health(ctx); err != nil {
		ok = false
		v.Error = shortErr(errors.New(redactDiag(err.Error())))
	} else if pid, err := h.Agent.PID(ctx); err == nil {
		v.PID = pid
	}
	v.OK = &ok

	healthCache.mu.Lock()
	healthCache.at, healthCache.v = time.Now(), v
	healthCache.mu.Unlock()
	return v
}

// ---- fast health report after an agent restart ----

// Swappable for tests.
var (
	healthWatchEvery = time.Second
	healthWatchMax   = 60 * time.Second
)

// watchAgentHealth polls the agent's health every second after a restart (up to a minute) and
// sends a resources frame as soon as the state changes, so the hub sees agent_ok right away
// instead of at the next heartbeat. One watcher runs at a time; a restart during a watch
// simply restarts its polling window.
func (h *Handler) watchAgentHealth() {
	if h.Agent == nil || h.ResourcesFn == nil {
		return
	}
	if !h.healthWatching.CompareAndSwap(false, true) {
		h.healthWatchKick.Store(true)
		return
	}
	go func() {
		defer h.healthWatching.Store(false)
		healthCache.reset()
		var last *bool
		deadline := time.Now().Add(healthWatchMax)
		t := time.NewTicker(healthWatchEvery)
		defer t.Stop()
		for {
			v := h.agentHealth()
			if v.OK != nil && (last == nil || *last != *v.OK) {
				ok := *v.OK
				last = &ok
				h.send(TypeResources, h.ResourcesFn())
			}
			if v.OK != nil && *v.OK {
				return
			}
			if h.healthWatchKick.CompareAndSwap(true, false) {
				deadline = time.Now().Add(healthWatchMax)
				last = nil
			}
			select {
			case <-h.base().Done():
				return
			case <-t.C:
				healthCache.reset()
				if time.Now().After(deadline) {
					return
				}
			}
		}
	}()
}
