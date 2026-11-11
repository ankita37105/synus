package link

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"regexp"
	"runtime"
	"sync"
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
	// RulesFile caches the last pushed rules for the per-run note (link state dir).
	RulesFile string
	// LinkFiles are removed on uninstall (state, key, replay, release, ...).
	LinkFiles []string
	Updater   Updater
	Services  Services
	// Base bounds background work (runs, updates); it outlives any one connection.
	Base context.Context

	mu             sync.Mutex
	sess           Sender
	pending        []pendingFrame
	restartPending bool
	restarting     bool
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
	if env.Kind == envelope.KindModel {
		h.agentEnvChanged()
	}
}

// agentEnvChanged records that the agent must restart to pick up .env/config.yaml
// changes (it reads them at startup). The restart waits until no task is running.
func (h *Handler) agentEnvChanged() {
	h.mu.Lock()
	h.restartPending = true
	h.mu.Unlock()
	h.maybeRestartAgent()
}

// maybeRestartAgent starts one coalesced restart when one is pending, no task is
// running and no restart is already in flight.
func (h *Handler) maybeRestartAgent() {
	h.mu.Lock()
	if !h.restartPending || h.restarting || len(h.tasks) > 0 || h.Services == nil {
		h.mu.Unlock()
		return
	}
	h.restartPending = false
	h.restarting = true
	h.mu.Unlock()
	go func() {
		err := h.Services.RestartAgent(h.base())
		h.mu.Lock()
		h.restarting = false
		h.mu.Unlock()
		if err != nil {
			h.Log.Warn("restarting the agent after a key change failed", "error", err)
		} else {
			h.Log.Info("agent restarted to load new model keys")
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

// HelloData is the payload of the hello frame: node id, both component versions and,
// when an update failed on this node, the failed versions (the hub must not re-announce
// them): {"node_id","agent_version","link_version","arch","update_failed":{"agent":"..","link":".."}}.
func (h *Handler) HelloData() map[string]any {
	d := map[string]any{"node_id": h.NodeID, "agent_version": h.AgentVersion(), "link_version": h.LinkVersion, "arch": runtime.GOARCH}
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
	res, err := h.Updater.Apply(h.base(), comp, d.Version, d.SHA256)
	extra := map[string]any{"component": comp, "version": res.Version, "rolled_back": res.RolledBack, "previous": res.Previous}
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
		time.AfterFunc(time.Second, func() { _ = h.Services.DisableLink(h.base()) })
	}
}

// ---- schedules (agent cron jobs) ----

// agentJobID is the agent's job id syntax (gateway/platforms/api_server.py _JOB_ID_RE).
var agentJobID = regexp.MustCompile(`^[a-f0-9]{12}$`)

const maxSchedules = 200

func (h *Handler) handleScheduleSet(f Frame) {
	var d ScheduleSetData
	if err := json.Unmarshal(f.Data, &d); err != nil || !agentJobID.MatchString(d.ScheduleID) {
		h.ack(f, errors.New("invalid schedule_set payload"), nil)
		return
	}
	if h.Agent == nil {
		h.ack(f, errors.New("no agent on this node"), nil)
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 20*time.Second)
	err := h.Agent.SetJobEnabled(ctx, d.ScheduleID, d.Enabled)
	cancel()
	extra := map[string]any{"schedule_id": d.ScheduleID, "enabled": d.Enabled}
	if err != nil {
		h.Log.Warn("schedule_set failed", "schedule_id", d.ScheduleID, "enabled", d.Enabled, "error", err)
		var ae *hermes.APIError
		if errors.As(err, &ae) && ae.Status == 404 {
			h.ack(f, errors.New("no such schedule on this node"), extra)
		} else {
			h.ack(f, errors.New("could not update the schedule on the agent"), extra)
		}
		return
	}
	h.Log.Info("schedule updated", "schedule_id", d.ScheduleID, "enabled", d.Enabled)
	h.ack(f, nil, extra)
	h.ReportSchedules(true)
}

// ReportSchedules sends `schedules` when the list changed since the last send on this
// connection (or always with force). Errors (agent down, cron unavailable) are silent.
func (h *Handler) ReportSchedules(force bool) {
	if h.Agent == nil || h.session() == nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	jobs, err := h.Agent.ListJobs(ctx)
	cancel()
	if err != nil {
		h.Log.Debug("listing agent schedules failed", "error", err)
		return
	}
	list := SchedulesFromJobs(jobs)
	b, _ := json.Marshal(list)
	sum := sha256.Sum256(b)
	h.mu.Lock()
	same := h.schedSent && sum == h.schedHash
	h.mu.Unlock()
	if same && !force {
		return
	}
	if h.send(TypeSchedules, map[string]any{"schedules": list}) {
		h.mu.Lock()
		h.schedHash, h.schedSent = sum, true
		h.mu.Unlock()
	}
}

// Schedule is one entry of the `schedules` frame.
type Schedule struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Cron       string `json:"cron"`
	Enabled    bool   `json:"enabled"`
	NextRun    *int64 `json:"next_run"`
	LastStatus string `json:"last_status"`
}

// SchedulesFromJobs maps agent cron jobs to contract schedules.
func SchedulesFromJobs(jobs []hermes.Job) []Schedule {
	out := make([]Schedule, 0, len(jobs))
	for _, j := range jobs {
		if !agentJobID.MatchString(j.ID) {
			continue
		}
		s := Schedule{ID: j.ID, Name: cleanText(j.Name, 200), Enabled: j.Enabled == nil || *j.Enabled}
		if j.State == "paused" {
			s.Enabled = false
		}
		if e, ok := j.Schedule["expr"].(string); ok && e != "" {
			s.Cron = e
		} else if j.ScheduleDisplay != "" {
			s.Cron = j.ScheduleDisplay
		} else if d, ok := j.Schedule["display"].(string); ok {
			s.Cron = d
		}
		s.Cron = cleanText(s.Cron, 100)
		if j.LastStatus != nil {
			s.LastStatus = cleanText(*j.LastStatus, 200)
		}
		s.NextRun = parseNextRun(j.NextRunAt)
		out = append(out, s)
		if len(out) == maxSchedules {
			break
		}
	}
	return out
}

func parseNextRun(v any) *int64 {
	var t time.Time
	switch x := v.(type) {
	case float64:
		if x <= 0 {
			return nil
		}
		n := int64(x)
		return &n
	case string:
		var err error
		if t, err = time.Parse(time.RFC3339Nano, x); err != nil {
			if t, err = time.Parse("2006-01-02T15:04:05.999999999", x); err != nil {
				return nil
			}
		}
	default:
		return nil
	}
	n := t.Unix()
	return &n
}
