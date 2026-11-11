package orch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/synus/hub/internal/contracts"
)

// Auto server selection thresholds (docs/SYNUS-API.md "Server choice").
const (
	minDiskFreeGB  = 2.0
	maxMemUsedPct  = 90.0
	runningWeight  = 30.0
	cpuWeight      = 0.5
	memWeight      = 0.5
	autoNodeID     = "auto"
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
	// ThreadNodeID is the thread's own server; used for quick chats when NodeID is "".
	ThreadNodeID string
	// Project is the thread's project (nil for a quick chat).
	Project *contracts.Project
	// SecretID optionally forces the model key.
	SecretID string
	// PreferSecretID is tried first when no key is forced (delegation).
	PreferSecretID string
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
	case req == "" && proj == nil && in.ThreadNodeID != "":
		target = in.ThreadNodeID
	}

	var res Resolved
	var err error
	if target != "" {
		res, err = o.useNode(ctx, in, target)
	} else {
		res, err = o.autoPick(ctx, in)
	}
	if err != nil {
		return Resolved{}, err
	}
	if res.Model, err = modelFor(in, res.Secret); err != nil {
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
			if res.Model, err = modelFor(in, res.Secret); err != nil {
				return Resolved{}, err
			}
		}
		res.Project = &p2
	}
	return res, nil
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
	if node.PubKey == "" {
		return Resolved{}, errf(http.StatusConflict, "node_not_ready", "this server has not finished installing")
	}
	if !o.link.IsOnline(node.ID) {
		return Resolved{}, errf(http.StatusConflict, "node_offline", "the server is offline")
	}
	sec, rerr := o.secretFor(ctx, in, node.ID)
	if rerr != nil {
		return Resolved{}, rerr
	}
	return Resolved{Node: node, Secret: sec}, nil
}

// secretFor returns the model key to use on a node: the forced one (must be
// acked there), else the preferred one when acked, else the node's first.
func (o *Orch) secretFor(ctx context.Context, in ResolveIn, nodeID string) (contracts.Secret, *Error) {
	if in.SecretID != "" {
		sec, err := o.st.GetSecret(ctx, in.UserID, in.SecretID)
		if errors.Is(err, contracts.ErrNotFound) || (err == nil && sec.Kind != "model") {
			return contracts.Secret{}, errf(http.StatusNotFound, "secret_not_found", "no such model key")
		}
		if err != nil {
			return contracts.Secret{}, errf(http.StatusInternalServerError, "internal", "could not load model key")
		}
		on, err := o.st.ModelSecretOnNode(ctx, in.UserID, sec.ID, nodeID)
		if err != nil {
			return contracts.Secret{}, errf(http.StatusInternalServerError, "internal", "could not check model key")
		}
		if !on {
			return contracts.Secret{}, errf(http.StatusBadRequest, "model_not_on_node", "that model key is not installed on this server")
		}
		return sec, nil
	}
	if in.PreferSecretID != "" {
		if on, err := o.st.ModelSecretOnNode(ctx, in.UserID, in.PreferSecretID, nodeID); err == nil && on {
			if sec, err := o.st.GetSecret(ctx, in.UserID, in.PreferSecretID); err == nil {
				return sec, nil
			}
		}
	}
	sec, err := o.st.FirstModelSecretOnNode(ctx, in.UserID, nodeID)
	if errors.Is(err, contracts.ErrNotFound) {
		return contracts.Secret{}, errf(http.StatusBadRequest, "no_model", "add a model key to this server first")
	}
	if err != nil {
		return contracts.Secret{}, errf(http.StatusInternalServerError, "internal", "could not load model key")
	}
	return sec, nil
}

// autoPick chooses the best server: online, ready, holding a usable model key,
// healthy; lowest load score wins (ties keep the node list order).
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
	)
	for _, n := range nodes {
		if n.PubKey == "" || !o.link.IsOnline(n.ID) || !Healthy(n.Resources) {
			continue
		}
		sec, serr := o.secretFor(ctx, in, n.ID)
		if serr != nil {
			if serr.Status == http.StatusInternalServerError {
				return Resolved{}, serr
			}
			continue // no usable key there
		}
		if _, merr := modelFor(in, sec); merr != nil {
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
		return Resolved{}, errNoServer()
	}
	return best, nil
}

// DefaultModel reads the model name from a model secret's display meta.
func DefaultModel(sec contracts.Secret) string {
	var meta struct {
		DefaultModel string `json:"default_model"`
	}
	_ = json.Unmarshal(sec.Meta, &meta)
	return strings.TrimSpace(meta.DefaultModel)
}

// modelFor is the requested model, else the key's default model.
func modelFor(in ResolveIn, sec contracts.Secret) (string, error) {
	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = DefaultModel(sec)
	}
	if model == "" {
		return "", errf(http.StatusBadRequest, "model_required", "choose a model")
	}
	return model, nil
}
