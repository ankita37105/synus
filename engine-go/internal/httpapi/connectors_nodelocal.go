package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Catalog connectors of kind node_local run as stdio MCP servers on one of the
// user's servers. The hub keeps the connection (env sealed like any connector
// secret) and pushes command/args/env to that server's agent over the link
// (agent_api: PUT /synus/mcp/{name}); the agent adds it to mcp_servers and reloads.

type nodeMCPPush struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env,omitempty"`
}

// pushErr is a failed push, ready to be written as an API error.
type pushErr struct {
	status    int
	code, msg string
	relay     error // set when writeRelayErr should map it
}

func (p *pushErr) write(w http.ResponseWriter) {
	if p.relay != nil {
		writeRelayErr(w, p.relay)
		return
	}
	writeErrCode(w, p.status, p.code, p.msg)
}

// pushNodeMCP puts (spec != nil) or removes the server entry on the node.
func (s *server) pushNodeMCP(ctx context.Context, userID, nodeID, name string, spec *connectors.NodeSpec) *pushErr {
	req := wire.AgentAPIData{Method: http.MethodDelete, Path: "/synus/mcp/" + name}
	if spec != nil {
		body, _ := json.Marshal(nodeMCPPush{Command: spec.Command, Args: spec.Args, Env: spec.Env})
		req = wire.AgentAPIData{Method: http.MethodPut, Path: "/synus/mcp/" + name, Body: body}
	}
	tooOld := &pushErr{status: http.StatusConflict, code: "link_too_old", msg: "this server is too old to run connectors; update the server"}
	rep, err := s.deps.Link.AgentAPI(ctx, userID, nodeID, req)
	if err != nil {
		var ne *linkhub.NodeError
		switch {
		case errors.As(err, &ne) && ne.Code == wire.CodeNotAllowed,
			errors.Is(err, linkhub.ErrNotSupported), errors.Is(err, linkhub.ErrNotImplemented):
			return tooOld // an older link does not know the route
		}
		return &pushErr{relay: err}
	}
	switch {
	case rep.Status == http.StatusNotFound || rep.Status == http.StatusMethodNotAllowed:
		return tooOld // an older agent does not serve it
	case rep.Status >= 400:
		return &pushErr{status: http.StatusBadGateway, code: "node_push_failed", msg: "the server could not apply the connector"}
	}
	return nil
}

// connectNodeLocal handles POST /api/connectors/catalog/{id}/connect for node_local entries.
func (s *server) connectNodeLocal(w http.ResponseWriter, r *http.Request, userID string, e connectors.CatalogEntry, in catalogConnectBody) {
	if in.NodeID == "" {
		writeErrCode(w, http.StatusBadRequest, "node_required", "choose the server this connector should run on")
		return
	}
	if s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "node_link_unavailable", "servers are not enabled on this hub")
		return
	}
	n, err := s.deps.Store.GetNode(r.Context(), userID, in.NodeID)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return
	}
	if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "internal", "could not load the server")
		return
	}
	e, spec, err := s.mgr().NodeLocalSpec(e.ID, in.Env)
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	c, err := s.mgr().SaveNodeLocal(r.Context(), userID, e, n.ID, in.Label, spec)
	if err != nil {
		writeConnectorErr(w, err)
		return
	}
	if perr := s.pushNodeMCP(r.Context(), userID, n.ID, spec.Name, &spec); perr != nil {
		// Nothing runs on the server: do not keep a connection that is not there.
		_ = s.mgr().Delete(context.WithoutCancel(r.Context()), userID, c.ID)
		perr.write(w)
		return
	}
	writeJSON(w, http.StatusCreated, toConnectorJSON(c))
}

// disconnectNodeLocal removes the server entry before the hub row goes. It
// returns true when it already answered with an error: the connection stays so
// the user can retry once the server is back. ?force=1 deletes the hub row
// even when the server cannot be reached.
func (s *server) disconnectNodeLocal(w http.ResponseWriter, r *http.Request, userID, id string) (failed bool) {
	nodeID, name, err := s.mgr().NodeLocalTarget(r.Context(), userID, id)
	if err != nil || r.URL.Query().Get("force") == "1" {
		if err == nil && s.deps.Link != nil { // forced: still try, ignore the outcome
			_ = s.pushNodeMCP(r.Context(), userID, nodeID, name, nil)
		}
		return false
	}
	if s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "node_link_unavailable", "servers are not enabled on this hub")
		return true
	}
	if perr := s.pushNodeMCP(r.Context(), userID, nodeID, name, nil); perr != nil {
		perr.write(w)
		return true
	}
	return false
}
