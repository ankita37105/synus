// Command synus-loadtest is a local load/performance harness for the Synus hub
// (engine-go). It builds the hub fresh, starts it against a throw-away SQLite
// data dir on loopback and drives it with virtual browsers and fake synus-link
// nodes. It refuses to talk to anything but a loopback address.
//
//	go run . -users 60 -duration 30s -tiers 50,200,500 -pprof
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Config struct {
	Repo         string
	Users        int
	Duration     time.Duration
	Events       int
	Tiers        []int
	TierSteady   time.Duration
	Think        time.Duration
	Logins       int
	Heartbeat    time.Duration
	Pprof        bool
	Compress     bool
	URL          string
	SkipBuild    bool
	Bin          string
	OutDir       string
	SeedConc     int
	NodeConc     int
	ChatPct      int
	NodesPerOwn  int
	ChatDeltas   int
	BuildRetries int
}

type Run struct {
	cfg  Config
	hub  *Hub
	h    *Harness
	rec  *Recorder
	smp  *Sampler
	out  string // result dir
	work string

	profiles []profJob
	notes    []string

	owners   []*VU
	pool     []*NodeRec
	ownerTag string
}

type profJob struct {
	name string
	file string
	wait chan struct{}
}

func main() {
	var c Config
	var tiers string
	flag.StringVar(&c.Repo, "repo", "", "path to engine-go (default ../../engine-go relative to this folder)")
	flag.IntVar(&c.Users, "users", 60, "virtual users (each: 1 account, 1 sync websocket, 1 fake node)")
	flag.DurationVar(&c.Duration, "duration", 30*time.Second, "length of the mixed REST/chat phase")
	flag.IntVar(&c.Events, "events", 500, "streamed deltas per user used to seed the sync log (replay size is about this + 8)")
	flag.StringVar(&tiers, "tiers", "50,200,500", "fake node tiers (comma separated, empty to skip)")
	flag.DurationVar(&c.TierSteady, "tier-steady", 12*time.Second, "steady-state time per node tier")
	flag.DurationVar(&c.Think, "think", 150*time.Millisecond, "mean think time between requests of one user (0 = closed loop)")
	flag.IntVar(&c.Logins, "logins", 2, "extra logins per user (hub limits 10 per account per 15 min)")
	flag.DurationVar(&c.Heartbeat, "hb", 10*time.Second, "fake node heartbeat period (real synus-link: 30s; hub throttles resources to >=10s)")
	flag.BoolVar(&useMinPath, "hub-short-path", true, "windows: run the hub with a short PATH so failing sqlite-vec LoadLibrary probes stay cheap")
	flag.BoolVar(&c.Pprof, "pprof", true, "build the hub with an injected pprof listener (go build -overlay; engine-go is not modified) and capture profiles")
	flag.BoolVar(&c.Compress, "ws-compress", true, "negotiate permessage-deflate on /api/sync like browsers do")
	flag.StringVar(&c.URL, "url", "", "use an already running LOOPBACK hub instead of building one (no pprof/CPU sampling)")
	flag.BoolVar(&c.SkipBuild, "skip-build", false, "reuse -bin without building")
	flag.StringVar(&c.Bin, "bin", "", "hub binary path (default: temp dir)")
	flag.StringVar(&c.OutDir, "out", "results", "results directory")
	flag.IntVar(&c.SeedConc, "seed-conc", 32, "concurrent users while seeding")
	flag.IntVar(&c.NodeConc, "node-conc", 64, "concurrent node registrations per tier")
	flag.IntVar(&c.ChatPct, "chat-pct", 5, "percent of REST-phase operations that post a chat message")
	flag.IntVar(&c.NodesPerOwn, "nodes-per-owner", 8, "fake nodes per account (hub limit: 10 join tokens/user/hour)")
	flag.IntVar(&c.BuildRetries, "build-retries", 12, "go build attempts (the tree is being edited by others; 20s apart)")
	flag.IntVar(&c.ChatDeltas, "chat-deltas", 30, "deltas per chat run during the REST phase")
	flag.Parse()
	for _, p := range strings.Split(tiers, ",") {
		if p = strings.TrimSpace(p); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n <= 0 {
				fatalf("bad -tiers value %q", p)
			}
			c.Tiers = append(c.Tiers, n)
		}
	}
	if c.Repo == "" {
		wd, _ := os.Getwd()
		c.Repo = filepath.Join(wd, "..", "..", "engine-go")
	}
	c.Repo, _ = filepath.Abs(c.Repo)
	r := &Run{cfg: c}
	if err := r.run(); err != nil {
		fatalf("%v", err)
	}
}

func fatalf(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "FATAL: "+f+"\n", a...)
	os.Exit(1)
}

func logf(f string, a ...any) {
	fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(f, a...))
}

// parallel runs fn(0..n-1) with at most conc in flight.
func parallel(n, conc int, fn func(i int)) {
	if conc <= 0 || conc > n {
		conc = n
	}
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		sem <- struct{}{}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			fn(i)
		}(i)
	}
	wg.Wait()
}

func (r *Run) run() error {
	c := r.cfg
	ctx := context.Background()
	stamp := time.Now().Format("20060102-150405")
	r.out, _ = filepath.Abs(filepath.Join(c.OutDir, "run-"+stamp))
	if err := os.MkdirAll(r.out, 0o755); err != nil {
		return err
	}
	r.rec = NewRecorder()
	r.ownerTag = randHex(3)

	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil {
			return err
		}
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return fmt.Errorf("refusing to load-test non-loopback host %q (never point this at production)", host)
		}
		r.hub = &Hub{Base: strings.TrimRight(c.URL, "/"), WSBase: "ws" + strings.TrimPrefix(strings.TrimRight(c.URL, "/"), "http")}
		c.Pprof = false
		r.cfg = c
	} else {
		tmp, err := os.MkdirTemp("", "synus-load-")
		if err != nil {
			return err
		}
		r.work = tmp
		defer os.RemoveAll(tmp)
		bin := c.Bin
		if bin == "" {
			bin = filepath.Join(binDir(), "synus-hub-load")
			if os.PathSeparator == '\\' {
				bin += ".exe"
			}
		}
		bin, _ = filepath.Abs(bin)
		if !c.SkipBuild {
			logf("building synus-hub from %s (pprof=%v)", c.Repo, c.Pprof)
			t0 := time.Now()
			if err := buildHub(c.Repo, bin, "overlay/zz_pprof.go.txt", c.Pprof, c.BuildRetries); err != nil {
				return err
			}
			logf("build ok in %s", time.Since(t0).Round(time.Second))
		}
		hub, err := startHub(bin, tmp, c.Pprof)
		if err != nil {
			return err
		}
		defer hub.Stop()
		defer func() {
			if b, err := os.ReadFile(hub.LogPath); err == nil {
				_ = os.WriteFile(filepath.Join(r.out, "hub.log"), b, 0o644)
			}
		}()
		r.hub = hub
		logf("hub up at %s (data=%s)", hub.Base, hub.DataDir)
	}
	r.smp = NewSampler(r.hub)
	r.h = NewHarness(r.hub, r.rec, c.Compress)

	t0 := time.Now()
	users := r.makeUsers()
	if err := r.phaseRegister(users); err != nil {
		return err
	}
	r.phaseLogin(users)
	users = r.phaseSeed(ctx, users)
	if len(users) == 0 {
		return fmt.Errorf("no user finished seeding; see errors above")
	}
	socks := r.phaseReplay(ctx, users)
	r.phaseREST(ctx, users, socks)
	for _, s := range socks {
		s.Close()
	}
	for _, u := range users {
		if u.Node != nil {
			u.Node.Close()
		}
	}
	tierRes := r.phaseTiers(ctx)
	r.waitProfiles()
	r.finalProfiles()
	logf("total wall time %s", time.Since(t0).Round(time.Second))
	return r.report(tierRes)
}

// ---------- phases ----------

func (r *Run) makeUsers() []*VU {
	tag := randHex(3)
	us := make([]*VU, r.cfg.Users)
	for i := range us {
		us[i] = &VU{Idx: i, Email: fmt.Sprintf("load-%s-%d@example.test", tag, i), Pass: "load-test-pw-" + randHex(4), IP: r.h2ip()}
	}
	return us
}

// h2ip is used before the harness exists.
var preIP atomic.Uint32

func (r *Run) h2ip() string {
	i := preIP.Add(1) + 1<<20 // keep user IPs apart from the harness's node/probe IPs
	return fmt.Sprintf("10.%d.%d.%d", (i>>16)&255, (i>>8)&255, i&255)
}

func (r *Run) phaseRegister(users []*VU) error {
	r.smp.SetPhase("1-register+login")
	logf("registering %d users (bcrypt-bound, all at once)", len(users))
	var fails atomic.Int64
	parallel(len(users), len(users), func(i int) {
		if err := r.h.Register(users[i], "register"); err != nil {
			fails.Add(1)
			if fails.Load() < 4 {
				logf("register failed: %v", err)
			}
		}
	})
	if fails.Load() > 0 {
		return fmt.Errorf("%d registrations failed", fails.Load())
	}
	return nil
}

func (r *Run) phaseLogin(users []*VU) {
	n := r.cfg.Logins
	logf("login burst: %d users x %d logins", len(users), n)
	parallel(len(users), len(users), func(i int) {
		for k := 0; k < n; k++ {
			_ = r.h.Login(users[i], "login")
		}
	})
	r.warmVaults(users, "cold vault open (first GET /api/threads)")
	// steady background /api/me so the p50 is not cold-cache biased
	parallel(len(users), len(users), func(i int) {
		for k := 0; k < 3; k++ {
			_, _ = r.h.Do(users[i], "", "GET", "/api/me", nil, nil)
		}
	})
}

func (r *Run) phaseSeed(ctx context.Context, users []*VU) []*VU {
	r.smp.SetPhase("2-seed (node events -> sync log)")
	r.startCPUProfile("seed", 12)
	logf("seeding: each user gets a fake node, a model key, a thread and one streamed run of %d deltas", r.cfg.Events)
	t0 := time.Now()
	var ok atomic.Int64
	okUser := make([]bool, len(users))
	parallel(len(users), r.cfg.SeedConc, func(i int) {
		if err := r.seedUser(ctx, users[i]); err != nil {
			logf("seed user %d failed: %v", i, err)
			return
		}
		okUser[i] = true
		ok.Add(1)
	})
	el := time.Since(t0)
	r.waitProfiles()
	if ok.Load() < int64(len(users)) && r.hub.Pprof != "" {
		fetch("http://"+r.hub.Pprof+"/debug/pprof/goroutine?debug=2", filepath.Join(r.out, "goroutine-seedfail.txt"), 20*time.Second)
	}
	var out []*VU
	total := 0
	for i, u := range users {
		if okUser[i] {
			out = append(out, u)
			total += u.NEvents
		}
	}
	logf("seeded %d/%d users, %d events in %s (%.0f events/s end to end)", len(out), len(users), total, el.Round(time.Millisecond), float64(total)/el.Seconds())
	r.notes = append(r.notes, fmt.Sprintf("seed: %d users, %d events persisted in %.1fs = %.0f events/s aggregate", len(out), total, el.Seconds(), float64(total)/el.Seconds()))
	return out
}

func (r *Run) seedUser(ctx context.Context, u *VU) error {
	h := r.h
	node, err := h.StartNode(ctx, u, "seed-node", "", r.cfg.Heartbeat, r.cfg.Events)
	if err != nil {
		return fmt.Errorf("start node: %w", err)
	}
	u.Node, u.NodeID = node, node.NodeID
	sid := "m" + randHex(8)
	sealed := make([]byte, 96)
	for i := range sealed {
		sealed[i] = byte(rand.Intn(256))
	}
	t0 := time.Now()
	if _, err := h.Do(u, "POST /api/secrets (sealed to 1 node)", "POST", "/api/secrets", map[string]any{
		"id": sid, "kind": "model", "label": "load key",
		"meta":   map[string]any{"provider": "openai", "default_model": "gpt-4o-mini"},
		"sealed": map[string]string{node.NodeID: base64.StdEncoding.EncodeToString(sealed)},
	}, nil); err != nil {
		return err
	}
	acked := false
	for time.Since(t0) < 10*time.Second {
		var sr struct {
			Secrets []struct {
				ID    string   `json:"id"`
				Nodes []string `json:"nodes"`
			} `json:"secrets"`
		}
		if _, err := h.Do(u, "", "GET", "/api/secrets", nil, &sr); err == nil {
			for _, s := range sr.Secrets {
				for _, n := range s.Nodes {
					if s.ID == sid && n == node.NodeID {
						acked = true
					}
				}
			}
		}
		if acked {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !acked {
		h.rec.Add("secret push -> node ack -> visible", time.Since(t0), "timeout")
		return fmt.Errorf("model key never acked")
	}
	h.rec.Add("secret push -> node ack -> visible", time.Since(t0), "")

	var th struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if _, err := h.Do(u, "POST /api/threads", "POST", "/api/threads", map[string]string{"title": "seed", "node_id": node.NodeID}, &th); err != nil {
		return err
	}
	u.Threads = append(u.Threads, th.Thread.ID)
	var pm struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	t1 := time.Now()
	if _, err := h.Do(u, "POST /api/threads/{id}/messages", "POST", "/api/threads/"+th.Thread.ID+"/messages",
		map[string]any{"content": "seed the sync log", "node_id": node.NodeID, "mode": "fast"}, &pm); err != nil {
		return err
	}
	// wait for the node's run to be fully ingested
	done := false
	for time.Since(t1) < 120*time.Second {
		var tr struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		}
		if _, err := h.Do(u, "", "GET", "/api/tasks?status=done", nil, &tr); err == nil {
			for _, t := range tr.Tasks {
				if t.ID == pm.Task.ID {
					done = true
				}
			}
		}
		if done {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !done {
		h.rec.Add("seed: node streams run -> task done (ingest)", time.Since(t1), "timeout")
		return fmt.Errorf("run never reached done")
	}
	h.rec.Add("seed: node streams run -> task done (ingest)", time.Since(t1), "")

	var ev struct {
		Events []struct {
			Seq int64 `json:"seq_id"`
		} `json:"events"`
		Head int64 `json:"head_seq_id"`
	}
	if _, err := h.Do(u, "GET /api/events?since=0 (whole log)", "GET", "/api/events?since=0", nil, &ev); err != nil {
		return err
	}
	u.Head, u.NEvents = ev.Head, len(ev.Events)
	node.RunDeltas = r.cfg.ChatDeltas
	return nil
}

func (r *Run) phaseReplay(ctx context.Context, users []*VU) []*SyncClient {
	r.smp.SetPhase("3-sync websocket replay")
	// baseline: a handful of serial replays on an otherwise quiet hub
	nb := 5
	if nb > len(users) {
		nb = len(users)
	}
	logf("replay baseline: %d serial sync connects", nb)
	for _, u := range users[:nb] {
		sc, err := r.h.OpenSync(ctx, u, 0, u.Head, "baseline: ", false)
		if err != nil {
			continue
		}
		select {
		case <-sc.Done:
		case <-time.After(60 * time.Second):
		}
		sc.Close()
	}
	logf("replay burst: %d users open /api/sync at once and replay ~%d events each", len(users), users[0].NEvents)
	socks := make([]*SyncClient, len(users))
	t0 := time.Now()
	parallel(len(users), len(users), func(i int) {
		sc, err := r.h.OpenSync(ctx, users[i], 0, users[i].Head, "burst: ", true)
		if err == nil {
			socks[i] = sc
		}
	})
	for _, s := range socks {
		if s == nil {
			continue
		}
		select {
		case <-s.Done:
		case <-time.After(120 * time.Second):
		}
	}
	var live []*SyncClient
	var tot int64
	for _, s := range socks {
		if s != nil {
			live = append(live, s)
			tot += s.Events.Load()
		}
	}
	logf("burst replay finished in %s: %d/%d sockets, %d events delivered", time.Since(t0).Round(time.Millisecond), len(live), len(users), tot)
	return live
}

func (r *Run) phaseREST(ctx context.Context, users []*VU, socks []*SyncClient) {
	c := r.cfg
	r.smp.SetPhase("4-mixed REST + chat (sockets open)")
	secs := int(c.Duration.Seconds())
	r.startCPUProfile("rest", secs)
	logf("mixed phase: %d users for %s (think %s, %d%% chat, %d sync sockets open)", len(users), c.Duration, c.Think, c.ChatPct, len(socks))
	deadline := time.Now().Add(c.Duration)
	var wg sync.WaitGroup
	for _, u := range users {
		wg.Add(1)
		go func(u *VU) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(u.Idx) + time.Now().UnixNano()))
			for time.Now().Before(deadline) {
				x := rng.Intn(100)
				switch {
				case x < c.ChatPct:
					r.chatOnce(u)
				case x < 45:
					_, _ = r.h.Do(u, "GET /api/me", "GET", "/api/me", nil, nil)
				case x < 75:
					_, _ = r.h.Do(u, "GET /api/threads", "GET", "/api/threads", nil, nil)
				default:
					var th struct {
						Thread struct {
							ID string `json:"id"`
						} `json:"thread"`
					}
					if _, err := r.h.Do(u, "POST /api/threads", "POST", "/api/threads", map[string]string{"title": "load thread " + randHex(3), "node_id": u.NodeID}, &th); err == nil {
						u.ThreadMu.Lock()
						u.Threads = append(u.Threads, th.Thread.ID)
						u.ThreadMu.Unlock()
					}
				}
				if c.Think > 0 {
					time.Sleep(time.Duration(rng.ExpFloat64() * float64(c.Think)))
				}
			}
		}(u)
	}
	wg.Wait()
	// let in-flight chats settle so their latency is recorded
	time.Sleep(2 * time.Second)
	var dropped int
	for _, s := range socks {
		if e, _ := s.Err.Load().(error); e != nil {
			dropped++
		}
	}
	if dropped > 0 {
		r.notes = append(r.notes, fmt.Sprintf("%d of %d sync websockets were closed by the hub during the mixed phase (see hub log: 'ended:' lines)", dropped, len(socks)))
	}
}

func (r *Run) chatOnce(u *VU) {
	if u.Node == nil || !u.ChatBusy.CompareAndSwap(false, true) {
		return
	}
	defer u.ChatBusy.Store(false)
	u.ThreadMu.Lock()
	tid := u.Threads[0]
	u.ThreadMu.Unlock()
	var pm struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	start := time.Now()
	// register the tracker before the POST returns: the node may stream before the 202 arrives
	// (task id unknown until then, so track by looking at it right after; deltas arriving earlier are
	// counted from the POST time via the tracker created below)
	_, err := r.h.Do(u, "POST /api/threads/{id}/messages (chat)", "POST", "/api/threads/"+tid+"/messages",
		map[string]any{"content": "hello " + randHex(4), "node_id": u.NodeID, "mode": "fast"}, &pm)
	if err != nil || pm.Task.ID == "" {
		return
	}
	// wait for the run to finish so one user has one chat in flight
	for i := 0; i < 400; i++ {
		first, done := r.h.chatTimes(pm.Task.ID)
		if !done.IsZero() {
			if !first.IsZero() {
				r.rec.Add("chat: POST message -> first delta on sync WS", first.Sub(start), "")
			}
			r.rec.Add("chat: POST message -> task done on sync WS", done.Sub(start), "")
			r.h.chatForget(pm.Task.ID)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	r.h.chatForget(pm.Task.ID)
	r.rec.Add("chat: POST message -> task done on sync WS", 10*time.Second, "timeout (no done event within 10s)")
}

// ---------- node tiers ----------

type TierResult struct {
	Nodes          int     `json:"nodes"`
	Owners         int     `json:"owners"`
	Connected      int     `json:"connected"`
	ConnectWallS   float64 `json:"connect_wall_s"`
	OnlineSeen     int     `json:"online_seen_by_api"`
	DroppedByHub   int     `json:"dropped_by_hub_during_steady"`
	WriteErrs      int64   `json:"node_write_errors"`
	DisconnectS    float64 `json:"mass_disconnect_settle_s"`
	StillOnline    int     `json:"still_online_after_disconnect"`
	HeartbeatEvery string  `json:"heartbeat_every"`
}

func (r *Run) phaseTiers(ctx context.Context) []TierResult {
	var res []TierResult
	for i, n := range r.cfg.Tiers {
		res = append(res, r.runTier(ctx, n, i == len(r.cfg.Tiers)-1))
	}
	return res
}

func (r *Run) runTier(ctx context.Context, n int, last bool) TierResult {
	c := r.cfg
	prefix := fmt.Sprintf("nodes=%d: ", n)
	r.smp.SetPhase(fmt.Sprintf("5-node tier %d", n))
	tr := TierResult{Nodes: n, HeartbeatEvery: c.Heartbeat.String()}
	// Node identities and owner accounts persist across tiers (the hub allows 10
	// join tokens per account per hour): tier N enrols only the missing nodes,
	// then connects the first N, so tiers 2+ also exercise a reconnect storm.
	per := c.NodesPerOwn
	if per > 10 {
		per = 10
	}
	owners := (n + per - 1) / per
	tr.Owners = owners
	for len(r.owners) < owners {
		i := len(r.owners)
		r.owners = append(r.owners, &VU{Idx: i, Email: fmt.Sprintf("owner-%s-%d@example.test", r.ownerTag, i), Pass: "owner-pw-" + randHex(4), IP: r.h.nextIP()})
	}
	var fresh []*VU
	for _, o := range r.owners[:owners] {
		if o.Cookie == "" {
			fresh = append(fresh, o)
		}
	}
	if len(fresh) > 0 {
		logf("tier %d: registering %d owner accounts + touching their vaults", n, len(fresh))
		parallel(len(fresh), 16, func(i int) { _ = r.h.Register(fresh[i], "owner register") })
		r.warmVaults(fresh, "cold vault open (first GET /api/threads)")
	}
	ous := r.owners[:owners]
	for len(r.pool) < n {
		r.pool = append(r.pool, nil)
	}
	var enrolled atomic.Int64
	t0 := time.Now()
	logf("tier %d: enrolling missing nodes, then connecting %d (conc %d)", n, n, c.NodeConc)
	nodes := make([]*FakeNode, n)
	parallel(n, c.NodeConc, func(i int) {
		o := ous[i/per]
		if o.Cookie == "" {
			return
		}
		if r.pool[i] == nil {
			rec, err := r.h.EnrollNode(o, fmt.Sprintf("n%d", i), prefix)
			if err != nil {
				return
			}
			r.pool[i] = rec
			enrolled.Add(1)
		}
		nd, err := r.h.ConnectNode(ctx, r.pool[i], prefix, c.Heartbeat, 0)
		if err == nil {
			nodes[i] = nd
		}
	})
	logf("tier %d: %d newly enrolled", n, enrolled.Load())
	tr.ConnectWallS = time.Since(t0).Seconds()
	for _, nd := range nodes {
		if nd != nil {
			tr.Connected++
		}
	}
	logf("tier %d: %d/%d connected in %.1fs", n, tr.Connected, n, tr.ConnectWallS)

	if last {
		r.startCPUProfile(fmt.Sprintf("nodes%d", n), int(c.TierSteady.Seconds()))
	}
	tr.OnlineSeen = r.countOnline(ous, prefix+"GET /api/nodes (owner view)")

	// steady state: probes keep using the API while nodes heartbeat
	probes := ous
	if len(probes) > 12 {
		probes = probes[:12]
	}
	logf("tier %d: steady state for %s (heartbeat every %s) with %d probe users", n, c.TierSteady, c.Heartbeat, len(probes))
	deadline := time.Now().Add(c.TierSteady)
	var wg sync.WaitGroup
	for _, p := range probes {
		wg.Add(1)
		go func(p *VU) {
			defer wg.Done()
			for time.Now().Before(deadline) {
				_, _ = r.h.Do(p, prefix+"GET /api/me", "GET", "/api/me", nil, nil)
				_, _ = r.h.Do(p, prefix+"GET /api/nodes", "GET", "/api/nodes", nil, nil)
				_, _ = r.h.Do(p, prefix+"POST /api/threads", "POST", "/api/threads", map[string]string{"title": "probe"}, nil)
				time.Sleep(100 * time.Millisecond)
			}
		}(p)
	}
	wg.Wait()
	for _, nd := range nodes {
		if nd != nil {
			tr.WriteErrs += nd.WriteErrs.Load()
			if nd.dropped.Load() {
				tr.DroppedByHub++
			}
		}
	}

	// mass disconnect: every link drops at the same instant
	logf("tier %d: mass disconnect", n)
	r.smp.SetPhase(fmt.Sprintf("5-node tier %d mass disconnect", n))
	t1 := time.Now()
	for _, nd := range nodes {
		if nd != nil {
			nd.Close()
		}
	}
	for time.Since(t1) < 45*time.Second {
		on := r.countOnline(ous, "")
		if on == 0 {
			break
		}
		tr.StillOnline = on
		time.Sleep(250 * time.Millisecond)
	}
	tr.DisconnectS = time.Since(t1).Seconds()
	if time.Since(t1) < 45*time.Second {
		tr.StillOnline = 0
	}
	logf("tier %d: all offline after %.1fs (still online: %d)", n, tr.DisconnectS, tr.StillOnline)
	return tr
}

func (r *Run) countOnline(owners []*VU, op string) int {
	var total atomic.Int64
	parallel(len(owners), 16, func(i int) {
		var nr struct {
			Nodes []struct {
				Status string `json:"status"`
			} `json:"nodes"`
		}
		if _, err := r.h.Do(owners[i], op, "GET", "/api/nodes", nil, &nr); err == nil {
			for _, n := range nr.Nodes {
				if n.Status == "online" {
					total.Add(1)
				}
			}
		}
	})
	return int(total.Load())
}

// ---------- pprof ----------

func (r *Run) startCPUProfile(name string, secs int) {
	if r.hub == nil || r.hub.Pprof == "" || secs <= 0 {
		return
	}
	file := filepath.Join(r.out, "cpu-"+sanitize(name)+".pprof")
	j := profJob{name: name, file: file, wait: make(chan struct{})}
	r.profiles = append(r.profiles, j)
	go func() {
		defer close(j.wait)
		fetch(fmt.Sprintf("http://%s/debug/pprof/profile?seconds=%d", r.hub.Pprof, secs), file, time.Duration(secs+30)*time.Second)
	}()
}

func (r *Run) waitProfiles() {
	for _, j := range r.profiles {
		<-j.wait
	}
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, s)
}

func fetch(u, file string, timeout time.Duration) {
	cl := &httpClientT{timeout: timeout}
	b, err := cl.get(u)
	if err == nil {
		_ = os.WriteFile(file, b, 0o644)
	}
}

func (r *Run) finalProfiles() {
	if r.hub == nil || r.hub.Pprof == "" {
		return
	}
	base := "http://" + r.hub.Pprof + "/debug/pprof/"
	for _, p := range []string{"heap", "mutex", "block"} {
		fetch(base+p, filepath.Join(r.out, p+".pprof"), 30*time.Second)
	}
	fetch(base+"goroutine?debug=1", filepath.Join(r.out, "goroutine.txt"), 30*time.Second)
}

// pprofTop runs `go tool pprof -top` and returns the text.
func (r *Run) pprofTop(file string, extra ...string) string {
	if _, err := os.Stat(file); err != nil {
		return ""
	}
	args := append([]string{"tool", "pprof", "-top", "-nodecount=40"}, extra...)
	args = append(args, r.hub.BinPath, file)
	cmd := exec.Command(goBin(), args...)
	cmd.Env = goEnv()
	b, _ := cmd.CombinedOutput()
	return string(b)
}

// ---------- report ----------

type Report struct {
	When      string         `json:"when"`
	Config    map[string]any `json:"config"`
	Ops       []OpSummary    `json:"ops"`
	Phases    []PhaseRes     `json:"hub_resources_by_phase"`
	Tiers     []TierResult   `json:"node_tiers"`
	LogIssues map[string]int `json:"hub_log_issue_counts"`
	Notes     []string       `json:"notes"`
	Machine   string         `json:"machine"`
}

func (r *Run) report(tiers []TierResult) error {
	c := r.cfg
	ops := r.rec.Summaries()
	rep := Report{
		When: time.Now().Format(time.RFC3339), Ops: ops, Tiers: tiers, Notes: r.notes,
		Config: map[string]any{"users": c.Users, "duration": c.Duration.String(), "events": c.Events, "tiers": c.Tiers, "think": c.Think.String(),
			"hb": c.Heartbeat.String(), "ws_compress": c.Compress, "pprof": c.Pprof, "backend": "SQLite (default), no Valkey, in-process rate limiters"},
		Machine: fmt.Sprintf("%d logical CPUs, hub and load generator share the host", numCPU()),
	}
	rep.Phases = r.smp.Results()
	if r.hub != nil && r.hub.LogPath != "" {
		rep.LogIssues = r.hub.LogProblems()
		if b, err := os.ReadFile(r.hub.LogPath); err == nil {
			_ = os.WriteFile(filepath.Join(r.out, "hub.log"), b, 0o644)
		}
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	_ = os.WriteFile(filepath.Join(r.out, "results.json"), b, 0o644)

	fmt.Println()
	fmt.Println("==================== RESULTS ====================")
	fmt.Println("(latency percentiles are over successful calls only; errors are counted separately)")
	fmt.Println()
	printTable(ops, func(o string) bool { return !strings.HasPrefix(o, "nodes=") })
	for _, n := range c.Tiers {
		fmt.Printf("\n--- fake nodes = %d ---\n", n)
		pre := fmt.Sprintf("nodes=%d: ", n)
		printTable(ops, func(o string) bool { return strings.HasPrefix(o, pre) })
	}
	fmt.Println("\n--- node tiers ---")
	for _, t := range tiers {
		fmt.Printf("nodes=%d owners=%d connected=%d connect_wall=%.1fs online_seen=%d dropped_by_hub=%d write_errs=%d mass_disconnect_settle=%.1fs still_online=%d\n",
			t.Nodes, t.Owners, t.Connected, t.ConnectWallS, t.OnlineSeen, t.DroppedByHub, t.WriteErrs, t.DisconnectS, t.StillOnline)
	}
	fmt.Println("\n--- hub process (sampled each second) ---")
	fmt.Printf("%-40s %6s %9s %9s %9s %9s %8s\n", "phase", "secs", "cpu avg%", "cpu max%", "rss max", "rss end", "handles")
	for _, p := range rep.Phases {
		fmt.Printf("%-40s %6.0f %9.0f %9.0f %7.0fMB %7.0fMB %8d\n", p.Phase, p.Seconds, p.CPUAvgPct, p.CPUMaxPct, p.RSSMaxMB, p.RSSEndMB, p.HandlesMax)
	}
	fmt.Println("(cpu % is of ONE core: 400% would saturate this 4-core host together with the load generator)")
	if len(rep.LogIssues) > 0 {
		fmt.Println("\n--- hub log ---")
		keys := make([]string, 0)
		for k := range rep.LogIssues {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("%-24s %d\n", k, rep.LogIssues[k])
		}
	}
	for _, n := range r.notes {
		fmt.Println("note:", n)
	}
	if r.hub != nil && r.hub.Pprof != "" {
		fmt.Println("\n==================== pprof (CPU, flat) ====================")
		for _, j := range r.profiles {
			txt := r.pprofTop(j.file)
			_ = os.WriteFile(strings.TrimSuffix(j.file, ".pprof")+".top.txt", []byte(txt), 0o644)
			fmt.Printf("\n### cpu profile: %s\n%s\n", j.name, head(txt, 28))
			cum := r.pprofTop(j.file, "-cum")
			_ = os.WriteFile(strings.TrimSuffix(j.file, ".pprof")+".cum.txt", []byte(cum), 0o644)
			fmt.Printf("--- cum, filtered to hub/sqlite/bcrypt/websocket frames\n%s\n", filterLines(cum, "synus/hub", "sqlite", "bcrypt", "websocket", "json."))
		}
		for _, p := range []string{"mutex", "block"} {
			txt := r.pprofTop(filepath.Join(r.out, p+".pprof"))
			_ = os.WriteFile(filepath.Join(r.out, p+".top.txt"), []byte(txt), 0o644)
			fmt.Printf("\n### %s profile (whole run)\n%s\n", p, head(txt, 18))
		}
		txt := r.pprofTop(filepath.Join(r.out, "heap.pprof"), "-sample_index=inuse_space")
		_ = os.WriteFile(filepath.Join(r.out, "heap.top.txt"), []byte(txt), 0o644)
		fmt.Printf("\n### heap in-use at end of run\n%s\n", head(txt, 18))
		if b, err := os.ReadFile(filepath.Join(r.out, "goroutine.txt")); err == nil {
			fmt.Println("### goroutines at end:", head(string(b), 1))
		}
	}
	fmt.Printf("\nresults written to %s\n", r.out)
	return nil
}

func head(s string, n int) string {
	ls := strings.Split(s, "\n")
	if len(ls) > n {
		ls = ls[:n]
	}
	return strings.Join(ls, "\n")
}

func filterLines(s string, subs ...string) string {
	var out []string
	for i, l := range strings.Split(s, "\n") {
		if i < 6 {
			out = append(out, l)
			continue
		}
		for _, sub := range subs {
			if strings.Contains(l, sub) {
				out = append(out, l)
				break
			}
		}
	}
	return head(strings.Join(out, "\n"), 26)
}

// warmVaults makes every user's per-user SQLite vault get opened (first touch),
// and records how long that takes: the hub opens vaults lazily under one
// global mutex (store.(*Store).vault) so a burst of first-time users serialises.
func (r *Run) warmVaults(users []*VU, op string) {
	t0 := time.Now()
	parallel(len(users), len(users), func(i int) {
		_, _ = r.h.Do(users[i], op, "GET", "/api/threads", nil, nil)
	})
	r.notes = append(r.notes, fmt.Sprintf("%s: %d users, burst finished after %.1fs", op, len(users), time.Since(t0).Seconds()))
}
