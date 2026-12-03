package link

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/seal"
	"github.com/synus/link/internal/update"
	"github.com/synus/link/internal/vault"
)

// Sender writes frames to the hub on the current connection.
type Sender interface {
	Send(typ string, data any) error
	SendFrame(f Frame, data any) error
}

// Updater applies an agent or link update (see package update).
type Updater interface {
	Apply(ctx context.Context, component, version, sha256 string) (update.Result, error)
}

// Services controls the agent service and this daemon.
type Services interface {
	StopAgent(ctx context.Context) error
	RestartAgent(ctx context.Context) error
	DisableLink(ctx context.Context) error
}

// AgentDisabler is optionally implemented by Services: remove Synus from the host so nothing stays
// enabled and the agent stays down after a reboot (remote uninstall). update.Services implements it
// with an "uninstall-host" trigger file that a root .path unit from install.sh turns into
// `synus-uninstall --yes`.
type AgentDisabler interface {
	DisableAgent(ctx context.Context) error
}

// Handler implements every hub-to-node frame. Secret values are never logged, and
// acks carry only short generic errors; details go to the journal.
type Handler struct {
	Log          *slog.Logger
	NodeID       string
	LinkVersion  string
	AgentVersion func() string
	// FailedVersion returns the version of a component ("agent"/"link") that failed on this node.
	FailedVersion func(component string) string
	Seal          *seal.Keypair
	Store         Store
	Replay        *envelope.Replay
	Agent         *hermes.Client
	// Home is the agent home (only used for development defaults).
	Home string
	// ResourcesFn builds the resources frame payload (set by Client); used to report the agent's
	// health right after a restart instead of waiting for the next heartbeat.
	ResourcesFn func() any
	// RulesFile caches the last pushed rules for the per-run note (link state dir).
	RulesFile string
	// LinkFiles are removed on uninstall (state, key, replay, release, ...).
	LinkFiles []string
	Updater   Updater
	Services  Services
	// HostUpdate gates installer self-updates through the hub (hostupdate.go; nil: off).
	HostUpdate *HostUpdater
	// Base bounds background work (runs, updates); it outlives any one connection.
	Base context.Context

	healthWatching atomic.Bool
	// liveOutput: a run frame said the hub takes step_output events (liveout.go).
	liveOutput      atomic.Bool
	healthWatchKick atomic.Bool
	mu              sync.Mutex
	sess            Sender
	pending         []pendingFrame
	restartPending  bool
	restarting      bool
	restartSince    time.Time // when the pending agent restart began waiting (drain.go)
	// updateWaitSince/Last: since when updates are refused because the node is busy (drain.go).
	updateWaitSince time.Time
	updateWaitLast  time.Time
	// mcpLast is the connector config last applied by this process (zero when none).
	mcpLast    MCPConfig
	mcpApplied bool
	tasks      map[string]*taskState
	schedHash  [32]byte
	schedSent  bool

	dmu   sync.Mutex // guards deleg
	deleg delegations

	storeOnce sync.Once
	storeQ    chan func()
}

type pendingFrame struct {
	typ  string
	data any
}

// SetSession installs (or clears, with nil) the live connection.
func (h *Handler) SetSession(s Sender) {
	h.mu.Lock()
	h.sess = s
	if s == nil {
		h.schedSent = false
		defer h.failPendingDelegations(errDelegateLost)
	}
	h.mu.Unlock()
}

func (h *Handler) session() Sender {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sess
}

// send writes to the current session; ok is false when there is none or the write failed.
func (h *Handler) send(typ string, data any) bool {
	s := h.session()
	if s == nil {
		return false
	}
	if err := s.Send(typ, data); err != nil {
		h.Log.Debug("send failed", "type", typ, "error", err)
		return false
	}
	return true
}

// sendOrQueue keeps important frames (terminal task events) for the next connection.
func (h *Handler) sendOrQueue(typ string, data any) {
	if h.send(typ, data) {
		return
	}
	h.mu.Lock()
	if len(h.pending) < 256 {
		h.pending = append(h.pending, pendingFrame{typ, data})
	}
	h.mu.Unlock()
}

// FlushPending resends queued frames after a reconnect.
func (h *Handler) FlushPending() {
	h.pvOnConnected() // vaultframes.go: pv.hello, pv.state and the outbox poller
	h.mu.Lock()
	q := h.pending
	h.pending = nil
	h.mu.Unlock()
	for i, p := range q {
		if !h.send(p.typ, p.data) {
			h.mu.Lock()
			h.pending = append(q[i:], h.pending...)
			h.mu.Unlock()
			return
		}
	}
}

func (h *Handler) base() context.Context {
	if h.Base != nil {
		return h.Base
	}
	return context.Background()
}

// ack answers frame f with a short public error (nil err means ok).
func (h *Handler) ack(f Frame, publicErr error, extra map[string]any) {
	d := map[string]any{"ref_id": f.ID, "ok": publicErr == nil}
	if publicErr != nil {
		d["error"] = publicErr.Error()
	}
	for k, v := range extra {
		d[k] = v
	}
	h.send(TypeAck, d)
}

// enqueueStore runs fn on the single store worker. Secret and config changes must
// apply in arrival order (push then delete), but must not block the websocket reader
// while a spool job waits behind a long bundle install.
func (h *Handler) enqueueStore(fn func()) {
	h.storeOnce.Do(func() {
		h.storeQ = make(chan func(), 1024)
		go func() {
			for fn := range h.storeQ {
				fn()
			}
		}()
	})
	h.storeQ <- fn
}

// Dispatch routes one frame. Store-changing frames run in order on the store
// worker; long-running ones (run, update, stop, respond, schedule_set) in their own goroutine.
func (h *Handler) Dispatch(f Frame) {
	if isPVFrame(f.Type) { // vaultframes.go
		h.dispatchPV(f)
		return
	}
	h.Log.Debug("frame", "type", f.Type, "id", f.ID)
	switch f.Type {
	case TypePing:
		h.send(TypePong, struct{}{})
	case TypePushSecret:
		h.enqueueStore(func() { h.handlePushSecret(f) })
	case TypeDeleteSecret:
		h.enqueueStore(func() { h.handleDeleteSecret(f) })
	case TypePushConfig:
		h.enqueueStore(func() { h.handlePushConfig(f) })
	case TypeUninstall:
		h.enqueueStore(func() { h.handleUninstall(f) })
	case TypeRun:
		go h.handleRun(f)
	case TypeStop:
		go h.handleStop(f)
	case TypeRespond:
		go h.handleRespond(f)
	case TypeUpdate:
		go h.handleUpdate(f)
	case TypeDelegateAck:
		h.handleDelegateAck(f)
	case TypeDelegateResult:
		h.handleDelegateResult(f)
	case TypeAck:
		// The hub answering one of our frames (delegate refusals); never acked back.
		h.handleRefAck(f)
	case TypeScheduleSet:
		go h.handleScheduleSet(f)
	// v3.3 VPS runtime; each handler lives in the file named.
	case TypeSteer:
		go h.handleSteer(f) // steer.go
	case TypeAgentAPI:
		go h.handleAgentAPI(f) // admin.go
	case TypeAgentConfig:
		h.enqueueStore(func() { h.handleAgentConfig(f) }) // admin.go (config writes stay ordered)
	case TypeDiagnostics:
		go h.handleDiagnostics(f) // diag.go
	case TypeRestartAgent:
		go h.handleRestartAgent(f) // diag.go
	case FrameAgentControl:
		go h.handleAgentControl(f) // agents.go
	case TypeHostUpdate:
		go h.handleHostUpdate(f) // hostupdate.go
	case TypeScheduleRunAck:
		h.handleScheduleRunAck(f) // schedules.go; never acked back
	default:
		h.Log.Warn("unknown frame type", "type", f.Type)
		h.ack(f, errors.New("unknown frame type"), nil)
	}
}

// Public errors for secret frames.
var (
	errEnvelopeInvalid = errors.New("envelope_invalid")
	errSecretPayload   = errors.New("payload_invalid")
	errSecretOpen      = errors.New("cannot_open_sealed")
	errSecretReplay    = errors.New("replay_rejected")
	errSecretStore     = errors.New("store_failed")
	errSecretDelete    = errors.New("delete_failed")
)

func (h *Handler) handlePushSecret(f Frame) {
	var d PushSecretData
	if err := json.Unmarshal(f.Data, &d); err != nil || !envelope.ValidID(d.SecretID) {
		h.ack(f, errSecretPayload, nil)
		return
	}
	extra := map[string]any{"secret_id": d.SecretID}
	pt, err := h.Seal.OpenB64(d.Sealed)
	if err != nil {
		h.Log.Warn("could not open sealed secret", "secret_id", d.SecretID)
		h.ack(f, errSecretOpen, extra)
		return
	}
	env, err := envelope.Parse(pt, d.SecretID, d.Kind)
	for i := range pt {
		pt[i] = 0
	}
	if err != nil {
		// envelope errors are fixed strings without secret material.
		h.Log.Warn("rejected sealed envelope", "secret_id", d.SecretID, "kind", d.Kind, "error", err)
		h.ack(f, errEnvelopeInvalid, extra)
		return
	}
	defer env.Wipe()
	if h.Replay != nil {
		if err := h.Replay.Check(env); err != nil {
			h.Log.Warn("rejected replayed envelope", "secret_id", d.SecretID, "ts", env.TS, "error", err)
			h.ack(f, errSecretReplay, extra)
			return
		}
	}
	// Display label: the sealed one if the browser included it, else the frame's.
	label := cleanName(env.Label)
	if label == "" {
		label = cleanName(d.Label)
	}
	ctx := h.base()
	switch env.Kind {
	case envelope.KindModel:
		// meta comes from the envelope only; frame.meta is display-only and ignored.
		meta := vault.ModelMeta{Provider: env.Provider, BaseURL: env.BaseURL, DefaultModel: env.DefaultModel}
		err = h.Store.PutModel(ctx, env.ID, label, meta, env.APIKey)
	case envelope.KindEnv:
		creds := vault.EnvCreds{Username: env.Creds.Username, Password: env.Creds.Password, Extra: env.Creds.Extra}
		err = h.Store.PutEnv(ctx, env.ID, label, vault.EnvMeta{SiteURL: env.SiteURL}, creds)
	case envelope.KindPlatformToken:
		err = h.putPlatformToken(ctx, env.ID, env.Env, env.Token) // admin.go
	}
	if err != nil {
		h.Log.Warn("storing secret failed", "secret_id", env.ID, "kind", env.Kind, "error", err)
		if code, ok := vault.PublicCode(err); ok {
			h.ack(f, errors.New(code), extra)
			return
		}
		h.ack(f, errSecretStore, extra)
		return
	}
	if h.Replay != nil {
		if err := h.Replay.Accept(env); err != nil {
			h.Log.Error("could not record envelope ts", "secret_id", env.ID, "error", err)
		}
	}
	h.Log.Info("secret stored", "secret_id", env.ID, "kind", env.Kind, "label", label)
	h.ack(f, nil, extra)
	if env.Kind == envelope.KindModel || env.Kind == envelope.KindPlatformToken {
		h.agentEnvChanged()
	}
}

// agentEnvChanged records that the agent must restart to pick up .env/config.yaml
// changes (it reads them at startup). The restart waits until no task is running.
func (h *Handler) agentEnvChanged() {
	h.mu.Lock()
	h.restartPending = true
	h.mu.Unlock()
	h.armRestartDrain() // drain.go: a restart that waits too long drains the runs and resumes them
	h.maybeRestartAgent()
}

// maybeRestartAgent starts one coalesced restart when one is pending, no task is
// running and no restart is already in flight.
func (h *Handler) maybeRestartAgent() {
	h.mu.Lock()
	if !h.restartPending || h.restarting || h.busyLocked() > 0 || h.Services == nil {
		h.mu.Unlock()
		return
	}
	h.restartPending = false
	h.restartSince = time.Time{}
	h.restarting = true
	h.mu.Unlock()
	go func() {
		err := h.Services.RestartAgent(h.base())
		h.mu.Lock()
		h.restarting = false
		h.mu.Unlock()
		if err != nil {
			h.Log.Warn("restarting the agent after a key change failed", "error", err)
			h.resumeAllParked()
		} else {
			h.Log.Info("agent restarted to load new model keys")
			h.watchAgentHealth()
			h.resumeAllParked() // drain.go: tasks parked for this restart continue
		}
		h.maybeRestartAgent()
	}()
}

func (h *Handler) handleDeleteSecret(f Frame) {
	var d DeleteSecretData
	if err := json.Unmarshal(f.Data, &d); err != nil || !envelope.ValidID(d.SecretID) {
		h.ack(f, errSecretPayload, nil)
		return
	}
	extra := map[string]any{"secret_id": d.SecretID}
	wasModel := true // unknown history: restart to be safe
	if h.Replay != nil {
		wasModel = h.Replay.Kind(d.SecretID) != envelope.KindEnv
	}
	if err := h.Store.Delete(h.base(), d.SecretID); err != nil {
		h.Log.Warn("deleting secret failed", "secret_id", d.SecretID, "error", err)
		h.ack(f, errSecretDelete, extra)
		return
	}
	if h.Replay != nil {
		if err := h.Replay.Deleted(d.SecretID); err != nil {
			h.Log.Error("could not record secret deletion", "secret_id", d.SecretID, "error", err)
		}
	}
	h.Log.Info("secret deleted", "secret_id", d.SecretID)
	h.ack(f, nil, extra)
	if wasModel {
		h.agentEnvChanged()
	}
}

// Caps returns the capabilities this link announces in hello.caps: each feature
// file reports the ones it has built (an empty list until then).
func (h *Handler) Caps() []string {
	var caps []string
	for _, c := range [][]string{runCaps(), steerCaps(), fileCaps(), adminCaps(), diagCaps(), scheduleCaps(), h.privCaps(), extraCaps(), h.agentCaps(), h.hostCaps()} {
		caps = append(caps, c...)
	}
	return caps
}

// extraCaps lists capabilities whose code lives outside this package's feature
// files (hub LLM proxy, privileged broker). They are added here once built.
func extraCaps() []string { return append(hubLLMCaps(), pvCaps()...) }

// HelloData is the payload of the hello frame: node id, both component versions and,
// when an update failed on this node, the failed versions (the hub must not re-announce
// them): {"node_id","agent_version","link_version","arch","update_failed":{"agent":"..","link":".."}}.
// v3.3 adds "protocol", "caps" and "active_tasks" (hub task ids still running here).
func (h *Handler) HelloData() map[string]any {
	d := map[string]any{"node_id": h.NodeID, "agent_version": h.AgentVersion(), "link_version": h.LinkVersion, "arch": runtime.GOARCH,
		"protocol": ProtocolVersion, "caps": nonNil(h.Caps()), "active_tasks": h.activeTasks()}
	h.hostHello(d) // hostupdate.go: host_sha
	if h.FailedVersion != nil {
		failed := map[string]string{}
		for _, c := range []string{update.ComponentAgent, update.ComponentLink} {
			if v := h.FailedVersion(c); v != "" {
				failed[c] = v
			}
		}
		if len(failed) > 0 {
			d["update_failed"] = failed
		}
	}
	return d
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// updateIdleWait is how long an update waits for running tasks to finish
// before it is refused with code busy (tests shorten it).
var updateIdleWait = 60 * time.Second

// waitIdle waits until no task is running, up to max; it reports whether the
// node is idle.
func (h *Handler) waitIdle(max time.Duration) bool {
	deadline := time.Now().Add(max)
	for {
		h.mu.Lock()
		n := h.busyLocked() // tasks parked for this update do not count (drain.go)
		h.mu.Unlock()
		if n == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-h.base().Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (h *Handler) handleUpdate(f Frame) {
	var d UpdateData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.Version == "" {
		h.ack(f, errors.New("update needs version and sha256"), nil)
		return
	}
	// A link update may carry one digest per platform instead of a single sha256.
	if s := d.SHA256ByPlatform[platformKey]; s != "" {
		d.SHA256 = s
	}
	if d.SHA256 == "" {
		h.ack(f, errors.New("update needs version and sha256"), nil)
		return
	}
	if h.Updater == nil {
		h.ack(f, errors.New("updates are not supported on this node"), nil)
		return
	}
	comp := d.Component
	if comp == "" {
		comp = update.ComponentAgent
	}
	h.Log.Info("update requested", "component", comp, "version", d.Version)
	// Never update during a run (G24): an agent update restarts the agent and a
	// link swap restarts this process. Refuse with code busy; the hub retries.
	// After updateDrainAfter of waiting the running tasks are parked and continue after the update (drain.go).
	if !h.waitIdle(updateIdleWait) {
		if since := h.noteUpdateWait(); time.Since(since) < updateDrainAfter || !h.drainRuns(drainReasonUpdate) {
			h.Log.Info("update refused: a task is running", "component", comp, "version", d.Version)
			h.ack(f, errors.New("a task is running on this server; try again when it finishes"),
				map[string]any{"component": comp, "code": CodeBusy})
			return
		}
	}
	h.clearUpdateWait()
	defer h.resumeAllParked() // no-op unless tasks were parked; after a link swap the next start resumes them
	res, err := h.Updater.Apply(h.base(), comp, d.Version, d.SHA256)
	extra := map[string]any{"component": comp, "version": res.Version, "rolled_back": res.RolledBack, "previous": res.Previous}
	if res.Smoke != nil { // post-update smoke run: passed|skipped|failed + a fixed public reason
		extra["smoke"], extra["smoke_reason"] = res.Smoke.Status, res.Smoke.Reason
	}
	if err != nil {
		// L4: details (paths, command output) stay in the journal.
		h.Log.Error("update failed", "component", comp, "version", d.Version, "rolled_back", res.RolledBack, "error", err)
		var ue *update.Error
		if errors.As(err, &ue) {
			extra["code"] = ue.Code
		}
		h.ack(f, errors.New(update.Public(err)), extra)
		return
	}
	if res.Finish != nil {
		// Link self-update: the binary is verified and staged. The ack goes out first because
		// the swap restarts this process; the new binary announces itself with its own hello.
		extra["restarting"] = true
		extra["target_version"] = d.Version
		h.ack(f, nil, extra)
		if err := res.Finish(); err != nil {
			h.Log.Error("could not start the synus-link swap", "version", d.Version, "error", err)
		}
		return
	}
	if comp == update.ComponentAgent {
		h.watchAgentHealth()
	}
	h.ack(f, nil, extra)
	h.send(TypeHello, h.HelloData())
}

func (h *Handler) handleUninstall(f Frame) {
	h.Log.Info("uninstall requested")
	var errs []error
	if h.Services != nil {
		errs = append(errs, h.Services.StopAgent(h.base()))
	}
	errs = append(errs, h.Store.WipeAll(h.base()))
	if h.Replay != nil {
		errs = append(errs, h.Replay.Reset())
	}
	for _, p := range h.LinkFiles {
		errs = append(errs, os.Remove(p))
	}
	var real []error
	for _, e := range errs {
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			real = append(real, e)
		}
	}
	if err := errors.Join(real...); err != nil {
		h.Log.Error("uninstall incomplete", "error", err)
		h.ack(f, errors.New("uninstall incomplete; see the node journal"), nil)
	} else {
		h.ack(f, nil, nil)
	}
	if h.Services != nil {
		// Give the ack a moment to flush, then take this daemon down for good.
		time.AfterFunc(time.Second, func() {
			// G8: also remove the units, so nothing Synus stays enabled (and the agent stays down after a reboot):
			// a root trigger unit from install.sh runs the uninstaller. Where the Services cannot do that, the link
			// just stops (its unit has ConditionPathExists on the state file the wipe removed).
			if d, ok := h.Services.(AgentDisabler); ok {
				if err := d.DisableAgent(h.base()); err != nil {
					h.Log.Warn("could not request the host uninstall", "error", err)
				}
			}
			_ = h.Services.DisableLink(h.base())
		})
	}
}
