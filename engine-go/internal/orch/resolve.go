package orch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Auto server selection thresholds (docs/SYNUS-API.md "Server choice").
const (
	minDiskFreeGB  = 2.0
	maxMemUsedPct  = 90.0
	runningWeight  = 30.0
	cpuWeight      = 0.5
	memWeight      = 0.5
	autoNodeID     = "auto"
	cloudNodeID    = "cloud" // the hub-run agent (cloudagent.NodeID); never a thread pin
	maxNodeIDChars = 128
)

// LoadScore is the auto-selection score of a node (lower is better):
// running tasks*30 + cpu_pct*0.5 + mem_used_pct*0.5.
func LoadScore(r contracts.NodeResources, running int) float64 {
	return float64(running)*runningWeight + r.CPUPct*cpuWeight + memUsedPct(r)*memWeight
}

func memUsedPct(r contracts.NodeResources) float64 {
	if r.MemTotalMB <= 0 {
		return 0
	}
	return float64(r.MemUsedMB) / float64(r.MemTotalMB) * 100
}

// Healthy reports whether a node may receive new work: at least 2 GB of free
// disk and at most 90% memory used. Resources a node never reported (zero
// totals) are not held against it.
func Healthy(r contracts.NodeResources) bool {
	if r.DiskTotalGB > 0 && r.DiskTotalGB-r.DiskUsedGB < minDiskFreeGB {
		return false
	}
	return memUsedPct(r) <= maxMemUsedPct
}

// ResolveIn describes where a message should run.
type ResolveIn struct {
	UserID string
	// NodeID is the request's node_id: "" or "auto" for automatic, else a node id.
	NodeID string
	// ThreadNodeID is the thread's own server; quick chats stay on it unless the
	// request names another server (so "auto" does not drift between servers).
	ThreadNodeID string
	// ThreadID, when ThreadNodeID is empty, lets a quick chat follow the server of
	// the thread's earlier runs (ThreadServer): the first run pins the thread.
	ThreadID string
	// Project is the thread's project (nil for a quick chat).
	Project *contracts.Project
	// SecretID optionally forces the model key.
	SecretID string
	// PreferSecretID is tried first when no key is forced (delegation).
	PreferSecretID string
	// Skip, when set, excludes servers from the automatic choice (delegation: servers that refuse delegations).
	Skip func(contracts.Node) bool
	// Model is the requested model name; empty = the key's default model.
	Model string
}

// Resolved is the chosen server, model key and model name (and the project,
// which may have just been pinned to the server).
type Resolved struct {
	Node    contracts.Node
	Secret  contracts.Secret
	Model   string
	Project *contracts.Project
}

// ResolveServer picks the server for a run: an explicit node, the project's
// pinned node, the thread's node (quick chats), or the least loaded healthy
// server that holds an acked model key. The first task of an unpinned project
// pins it to the chosen server. Failures are *Error values.
func (o *Orch) ResolveServer(ctx context.Context, in ResolveIn) (Resolved, error) {
	req := strings.TrimSpace(in.NodeID)
	if len(req) > maxNodeIDChars {
		return Resolved{}, errf(http.StatusBadRequest, "invalid_node_id", "node_id is too long")
	}
	explicit := req != "" && req != autoNodeID
	proj := in.Project

	target := ""
	switch {
	case proj != nil && proj.NodeID != "":
		if explicit && req != proj.NodeID {
			return Resolved{}, errf(http.StatusConflict, "project_pinned",
				"this project lives on another server; move it first")
		}
		target = proj.NodeID
	case explicit:
		target = req
	case proj == nil && !explicit:
		target = in.ThreadNodeID
		if target == cloudNodeID {
			target = ""
		}
		if target == "" && in.ThreadID != "" {
			target = o.ThreadServer(ctx, in.UserID, in.ThreadID)
		}
	}

	var res Resolved
	var err error
	if target != "" {
		res, err = o.useNode(ctx, in, target)
		if oe := (*Error)(nil); !explicit && proj == nil && errors.As(err, &oe) && oe.Code == "node_not_found" {
			target = "" // the thread's server was removed: choose again
		}
	}
	if target == "" {
		res, err = o.autoPick(ctx, in)
	}
	if err != nil {
		return Resolved{}, err
	}
	if res.Model, err = o.modelFor(ctx, in, res.Secret); err != nil {
		return Resolved{}, err
	}
	res.Project = proj
	if proj != nil && proj.NodeID == "" {
		// First task: pin. A concurrent first task may have pinned another
		// server already; follow the winner.
		p2, perr := o.st.PinProjectNode(ctx, in.UserID, proj.ID, res.Node.ID)
		if perr != nil {
			return Resolved{}, errf(http.StatusInternalServerError, "internal", "could not pin the project")
		}
		if p2.NodeID != res.Node.ID {
			res, err = o.useNode(ctx, in, p2.NodeID)
			if err != nil {
				return Resolved{}, err
			}
			if res.Model, err = o.modelFor(ctx, in, res.Secret); err != nil {
				return Resolved{}, err
			}
		}
		res.Project = &p2
	}
	return res, nil
}

// notReady builds the 409 for a server that cannot take the run now. code is
// the legacy error code kept for callers that do not know no_server_ready.
func notReady(code string, node contracts.Node, reason, msg string) *Error {
	e := errf(http.StatusConflict, code, msg)
	e.NoServer = &wire.NoServerReady{NodeID: node.ID, NodeName: node.Name, Reason: reason}
	return e
}

// readiness says why a node cannot take a run now ("" = it can, as far as its
// own state goes; the model key is checked separately). Order: install state,
// update, connection, agent health.
func (o *Orch) readiness(n contracts.Node) (code, reason, msg string) {
	switch {
	case n.Status == contracts.NodeStatusError:
		return "node_not_ready", wire.ReasonError, "the server's install failed"
	case n.PubKey == "" || n.Status == contracts.NodeStatusInstalling || n.Status == contracts.NodeStatusPendingHostConfirm:
		return "node_not_ready", wire.ReasonInstalling, "this server has not finished installing"
	case n.Status == contracts.NodeStatusUpdating:
		return "node_not_ready", wire.ReasonUpdating, "the server is being updated"
	case !o.link.IsOnline(n.ID):
		return "node_offline", wire.ReasonOffline, "the server is offline"
	case n.AgentOK != nil && !*n.AgentOK:
		return wire.CodeNoServerReady, wire.ReasonAgentDown, "the server is connected but its agent is not running"
	}
	return "", "", ""
}

// useNode validates one explicit server and finds its model key.
func (o *Orch) useNode(ctx context.Context, in ResolveIn, nodeID string) (Resolved, error) {
	node, err := o.st.GetNode(ctx, in.UserID, nodeID)
	if errors.Is(err, contracts.ErrNotFound) {
		return Resolved{}, errf(http.StatusNotFound, "node_not_found", "no such server")
	}
	if err != nil {
		return Resolved{}, errf(http.StatusInternalServerError, "internal", "could not load server")
	}
	if code, reason, msg := o.readiness(node); code != "" {
		return Resolved{}, notReady(code, node, reason, msg)
	}
	sec, rerr := o.secretFor(ctx, in, node)
	if rerr != nil {
		return Resolved{}, rerr
	}
	return Resolved{Node: node, Secret: sec}, nil
}

// hubStored reports whether a model secret's key lives on the hub (meta
// storage "hub"); such a key reaches a node through the hub LLM proxy.
func hubStored(sec contracts.Secret) bool {
	var meta struct {
		Storage string `json:"storage"`
	}
	_ = json.Unmarshal(sec.Meta, &meta)
	return meta.Storage == "hub"
}

// canProxy reports whether a hub-stored key may serve runs on the node: the
// link announced the hub LLM proxy capability (wire.CapHubLLM).
func canProxy(n contracts.Node) bool { return wire.HasCap(n.Caps, wire.CapHubLLM) }

// secretFor returns the model key to use on a node: the forced one, else the
// preferred one, else the node's first acked key, else (when the node has the
// hub_llm capability) the user's first hub-stored key. A key is usable when it
// is acked on the node (node-locked BYOK key) or is hub-stored and the node can
// use the hub LLM proxy; the run then names the hub secret id in
// model.secret_id and the node calls the proxy with it (header
// X-Synus-Secret-Id). A node with only a hub-stored key and no hub_llm
// capability fails with no_model (400) and the no_model_key detail.
func (o *Orch) secretFor(ctx context.Context, in ResolveIn, node contracts.Node) (contracts.Secret, *Error) {
	nodeID := node.ID
	usable := func(sec contracts.Secret) (bool, *Error) {
		on, err := o.st.ModelSecretOnNode(ctx, in.UserID, sec.ID, nodeID)
		if err != nil {
			return false, errf(http.StatusInternalServerError, "internal", "could not check model key")
		}
		return on || (hubStored(sec) && canProxy(node)), nil
	}
	if in.SecretID == "" {
		if cp, ok := o.poolFor(ctx, in.UserID, in.Model); ok {
			return o.poolSecret(ctx, in, node, cp)
		}
	}
	if in.SecretID != "" {
		sec, err := o.st.GetSecret(ctx, in.UserID, in.SecretID)
		if errors.Is(err, contracts.ErrNotFound) || (err == nil && sec.Kind != "model") {
			return contracts.Secret{}, errf(http.StatusNotFound, "secret_not_found", "no such model key")
		}
		if err != nil {
			return contracts.Secret{}, errf(http.StatusInternalServerError, "internal", "could not load model key")
		}
		ok, rerr := usable(sec)
		if rerr != nil {
			return contracts.Secret{}, rerr
		}
		if !ok {
			return contracts.Secret{}, errf(http.StatusBadRequest, "model_not_on_node", "that model key is not installed on this server")
		}
		return sec, nil
	}
	if in.PreferSecretID != "" {
		if sec, err := o.st.GetSecret(ctx, in.UserID, in.PreferSecretID); err == nil && sec.Kind == "model" {
			if ok, rerr := usable(sec); rerr == nil && ok {
				return sec, nil
			}
		}
	}
	sec, err := o.st.FirstModelSecretOnNode(ctx, in.UserID, nodeID)
	if err == nil {
		return sec, nil
	}
	if !errors.Is(err, contracts.ErrNotFound) {
		return contracts.Secret{}, errf(http.StatusInternalServerError, "internal", "could not load model key")
	}
	if canProxy(node) {
		secs, lerr := o.st.ListSecrets(ctx, in.UserID)
		if lerr != nil {
			return contracts.Secret{}, errf(http.StatusInternalServerError, "internal", "could not load model key")
		}
		for _, s := range secs {
			if s.Kind == "model" && hubStored(s) {
				return s, nil
			}
		}
	}
	e := notReady("no_model", node, wire.ReasonNoModelKey, "add a model key to this server first")
	e.Status = http.StatusBadRequest
	return contracts.Secret{}, e
}

// notReadyRank orders reasons from closest to usable (lower) to furthest, to
// name the most useful server when none can run the message.
func notReadyRank(reason string) int {
	switch reason {
	case wire.ReasonNoModelKey:
		return 0
	case wire.ReasonAgentDown:
		return 1
	case wire.ReasonUpdating:
		return 2
	case wire.ReasonInstalling:
		return 3
	case wire.ReasonOffline:
		return 4
	}
	return 5
}

// autoPick chooses the best server: online, ready, agent healthy, holding a
// usable model key (own or through the hub proxy), healthy; lowest load score
// wins (ties keep the node list order). When the user has servers but none
// qualifies, the error is a 409 no_server_ready naming the closest one; with no
// servers at all it is no_server_available.
func (o *Orch) autoPick(ctx context.Context, in ResolveIn) (Resolved, error) {
	nodes, err := o.st.ListNodes(ctx, in.UserID)
	if err != nil {
		return Resolved{}, errf(http.StatusInternalServerError, "internal", "could not load servers")
	}
	running, err := o.st.RunningTasksByNode(ctx, in.UserID)
	if err != nil {
		return Resolved{}, errf(http.StatusInternalServerError, "internal", "could not load server load")
	}
	var (
		best         Resolved
		score        float64
		found        bool
		modelMissing bool
		closest      *Error
	)
	consider := func(e *Error) {
		if closest == nil || notReadyRank(e.NoServer.Reason) < notReadyRank(closest.NoServer.Reason) {
			closest = e
		}
	}
	for _, n := range nodes {
		if in.Skip != nil && in.Skip(n) {
			continue
		}
		if code, reason, msg := o.readiness(n); code != "" {
			consider(notReady(code, n, reason, msg))
			continue
		}
		if !Healthy(n.Resources) {
			consider(notReady("no_server_available", n, wire.ReasonError, "the server is low on disk or memory")) // legacy code kept for delegation
			continue
		}
		sec, serr := o.secretFor(ctx, in, n)
		if serr != nil {
			if serr.Status == http.StatusInternalServerError {
				return Resolved{}, serr
			}
			if serr.NoServer != nil {
				consider(serr)
			}
			continue // no usable key there
		}
		if _, merr := o.modelFor(ctx, in, sec); merr != nil {
			modelMissing = true // no model requested and this key has no default
			continue
		}
		sc := LoadScore(n.Resources, running[n.ID])
		if !found || sc < score {
			best, score, found = Resolved{Node: n, Secret: sec}, sc, true
		}
	}
	if !found {
		if modelMissing {
			return Resolved{}, errf(http.StatusBadRequest, "model_required", "choose a model")
		}
		if closest != nil {
			closest.Status = http.StatusConflict
			if closest.Code != "no_server_available" {
				closest.Code = wire.CodeNoServerReady
			}
			return Resolved{}, closest
		}
		return Resolved{}, errNoServer()
	}
	return best, nil
}

// ThreadServer is the server a quick-chat thread is tied to: the server of its
// most recent server run (a thread is pinned by its first run). "" when it has
// none (new thread, or only Synus cloud runs).
func (o *Orch) ThreadServer(ctx context.Context, userID, threadID string) string {
	ts, err := o.st.ListTasks(ctx, userID, "")
	if err != nil {
		return ""
	}
	var node string
	var at time.Time
	for _, t := range ts {
		if t.ThreadID != threadID || t.NodeID == "" || t.NodeID == cloudNodeID || t.ParentTaskID != "" {
			continue
		}
		if node == "" || t.StartedAt.After(at) {
			node, at = t.NodeID, t.StartedAt
		}
	}
	return node
}

// DefaultModel reads the model name from a model secret's display meta.
func DefaultModel(sec contracts.Secret) string {
	var meta struct {
		DefaultModel string `json:"default_model"`
	}
	_ = json.Unmarshal(sec.Meta, &meta)
	return strings.TrimSpace(meta.DefaultModel)
}

// modelFor is the requested model, else the key's default model. The virtual
// "auto" model only exists in Synus cloud; on a server it means "the key's
// default model".
func modelFor(in ResolveIn, sec contracts.Secret) (string, error) {
	model := strings.TrimSpace(in.Model)
	if strings.EqualFold(model, autoNodeID) {
		model = ""
	}
	if model == "" {
		model = DefaultModel(sec)
	}
	if model == "" {
		return "", errf(http.StatusBadRequest, "model_required", "choose a model")
	}
	return model, nil
}
