package linkhub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/synus/hub/internal/wire"
)

// ErrNotImplemented is returned by relay calls that are not built yet.
var ErrNotImplemented = errors.New("linkhub: " + wire.CodeNotImplemented)

// ErrNotSupported means the node's link did not announce the capability the
// call needs (an older synus-link). Update the node to use the feature.
var ErrNotSupported = errors.New("linkhub: this server's link is too old for that; update the server")

// ErrInvalid is wrapped by errors for a request the hub itself refuses to send
// (a route or config key that is not on the wire allowlist, a body that is too big).
var ErrInvalid = errors.New("linkhub: invalid admin request")

// NodeError is a node's refusal: an ack with ok:false.
type NodeError struct {
	Code    string // ack code (wire.Code*), may be empty
	Message string
}

func (e *NodeError) Error() string {
	if e.Message == "" {
		return "node refused the request (" + e.Code + ")"
	}
	return e.Message
}

// Timeouts of the relay calls (the node's answer, not the agent's whole job).
const (
	agentAPITimeout    = 30 * time.Second
	agentConfigTimeout = 45 * time.Second
	diagnosticsTimeout = 45 * time.Second
	restartTimeout     = 30 * time.Second

	maxDiagLines = 2000
	maxQueryLen  = 2048
	// ackSlack is how much JSON framing an ack may add around a capped reply.
	ackSlack = 64 << 10
)

// The admin relay sends one request frame to a node and returns the reply
// carried in its ack (docs/SYNUS-API.md "VPS runtime frames"). Each call checks
// the node's owner and capability (wire.Cap*), applies a timeout and writes an
// audit line. Audit lines carry who/what/result only, never bodies or values.

// AgentAPI proxies one allowlisted agent admin call (wire.FrameAgentAPI).
func (h *Hub) AgentAPI(ctx context.Context, userID, nodeID string, req wire.AgentAPIData) (wire.AgentAPIReply, error) {
	var out wire.AgentAPIReply
	if !wire.AgentAPIAllowed(req.Method, req.Path) {
		h.audit(userID, nodeID, wire.FrameAgentAPI, req.Method+" "+clipLog(req.Path), "refused: not_allowed", 0)
		return out, &NodeError{Code: wire.CodeNotAllowed, Message: "that agent route is not allowed"}
	}
	if len(req.Query) > maxQueryLen || strings.ContainsAny(req.Query, "\r\n\x00#") {
		return out, fmt.Errorf("%w: bad query string", ErrInvalid)
	}
	if len(req.Body) > wire.MaxAgentAPIBody {
		return out, fmt.Errorf("%w: body too large", ErrInvalid)
	}
	err := h.relay(ctx, userID, nodeID, wire.CapAgentAPI, wire.FrameAgentAPI, req.Method+" "+clipLog(req.Path),
		agentAPITimeout, wire.MaxAgentAPIBody, req, &out)
	if err == nil && out.Status == 0 {
		out.Status = 200
	}
	return out, err
}

// AgentConfig reads or sets allowlisted agent config keys (wire.FrameAgentConfig).
func (h *Hub) AgentConfig(ctx context.Context, userID, nodeID string, req wire.AgentConfigData) (wire.AgentConfigReply, error) {
	var out wire.AgentConfigReply
	var detail string
	switch req.Op {
	case "get":
		req.Values = nil
		detail = "get"
	case "set":
		if len(req.Values) == 0 {
			return out, fmt.Errorf("%w: no values to set", ErrInvalid)
		}
		keys := make([]string, 0, len(req.Values))
		for k := range req.Values {
			if !wire.AgentConfigKeyAllowed(k) {
				h.audit(userID, nodeID, wire.FrameAgentConfig, "set "+clipLog(k), "refused: not_allowed", 0)
				return out, &NodeError{Code: wire.CodeNotAllowed, Message: "config key " + clipLog(k) + " is not allowed"}
			}
			if !wire.AgentConfigValueValid(k, req.Values[k]) {
				return out, fmt.Errorf("%w: invalid value for %s", ErrInvalid, clipLog(k))
			}
			keys = append(keys, k)
		}
		detail = "set " + strings.Join(sortedStrings(keys), ",")
	default:
		return out, fmt.Errorf("%w: op must be get or set", ErrInvalid)
	}
	err := h.relay(ctx, userID, nodeID, wire.CapAgentConfig, wire.FrameAgentConfig, detail,
		agentConfigTimeout, wire.MaxAgentAPIBody, req, &out)
	if err == nil && req.Op == "get" {
		// Never let a node hand back keys the panel is not meant to see.
		for k := range out.Values {
			if !wire.AgentConfigKeyAllowed(k) {
				delete(out.Values, k)
			}
		}
	}
	return out, err
}

// Diagnostics collects redacted logs and health from the node (wire.FrameDiagnostics).
func (h *Hub) Diagnostics(ctx context.Context, userID, nodeID string, req wire.DiagnosticsData) (wire.DiagnosticsReply, error) {
	var out wire.DiagnosticsReply
	secs, err := NormalizeDiagSections(req.Sections)
	if err != nil {
		return out, err
	}
	req.Sections = secs
	if req.Lines < 0 {
		return out, fmt.Errorf("%w: lines must be positive", ErrInvalid)
	}
	if req.Lines > maxDiagLines {
		req.Lines = maxDiagLines
	}
	err = h.relay(ctx, userID, nodeID, wire.CapDiagnostics, wire.FrameDiagnostics,
		"sections="+strings.Join(req.Sections, ","), diagnosticsTimeout, wire.MaxDiagnostics, req, &out)
	if err == nil {
		out = capDiagnostics(out)
	}
	return out, err
}

// RestartAgent asks the node to restart its agent (wire.FrameRestartAgent).
func (h *Hub) RestartAgent(ctx context.Context, userID, nodeID string, req wire.RestartAgentData) (wire.RestartAgentReply, error) {
	var out wire.RestartAgentReply
	err := h.relay(ctx, userID, nodeID, wire.CapDiagnostics, wire.FrameRestartAgent,
		fmt.Sprintf("force=%v", req.Force), restartTimeout, 0, req, &out)
	return out, err
}

// relay is the shared request/ack round trip. replyCap bounds the reply bytes
// (0: small replies only). Errors: contracts.ErrNotFound (not the user's node),
// ErrNotSupported, ErrOffline, ErrTimeout, *NodeError (ok:false ack).
func (h *Hub) relay(ctx context.Context, userID, nodeID, capName, frame, detail string, timeout time.Duration, replyCap int, data, out any) error {
	start := time.Now()
	res := "ok"
	defer func() { h.audit(userID, nodeID, frame, detail, res, time.Since(start)) }()

	n, err := h.st.GetNode(ctx, userID, nodeID) // owner check: ErrNotFound for another user's node
	if err != nil {
		res = "refused: " + errKind(err)
		return err
	}
	if !wire.HasCap(n.Caps, capName) {
		res = "refused: no_" + capName
		return ErrNotSupported
	}
	ack, err := h.Request(ctx, nodeID, frame, data, timeout)
	if err != nil {
		res = "failed: " + errKind(err)
		return err
	}
	var head struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if limit := replyCap + ackSlack; len(ack.Raw) > limit {
		res = "failed: reply_too_large"
		return &NodeError{Code: "reply_too_large", Message: "the server's reply was too large"}
	}
	_ = json.Unmarshal(ack.Raw, &head)
	if !ack.OK {
		code := head.Code
		if code == "" {
			code = "node_error"
		}
		msg := ack.Error
		if msg == "" {
			msg = head.Error
		}
		res = "node_refused: " + code
		return &NodeError{Code: code, Message: clip(msg, maxAckError)}
	}
	if out != nil && len(ack.Raw) > 0 {
		if err := json.Unmarshal(ack.Raw, out); err != nil {
			res = "failed: bad_reply"
			return &NodeError{Code: "bad_reply", Message: "the server sent an unreadable reply"}
		}
	}
	return nil
}

func (h *Hub) audit(userID, nodeID, frame, detail, result string, d time.Duration) {
	log.Printf("audit: node_admin user=%s node=%s frame=%s %s result=%s took=%dms",
		userID, nodeID, frame, clipLog(detail), result, d.Milliseconds())
}

func errKind(err error) string {
	switch {
	case errors.Is(err, ErrOffline):
		return "offline"
	case errors.Is(err, ErrTimeout):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "error"
	}
}

// capDiagnostics enforces wire.MaxDiagnostics on a node's reply.
func capDiagnostics(r wire.DiagnosticsReply) wire.DiagnosticsReply {
	total := 0
	for _, k := range sortedKeys(r.Sections) {
		v := r.Sections[k]
		if total+len(v) > wire.MaxDiagnostics {
			room := wire.MaxDiagnostics - total
			if room < 0 {
				room = 0
			}
			v = strings.ToValidUTF8(v[len(v)-room:], "")
			r.Sections[k] = v
			r.Truncated = true
		}
		total += len(v)
	}
	if r.Sections == nil {
		r.Sections = map[string]string{}
	}
	return r
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return sortedStrings(out)
}

func sortedStrings(s []string) []string {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s
}

// clipLog keeps one audit field short and on one line.
func clipLog(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return clip(s, 200)
}

// diagSectionNames are the section names the link understands (link/internal/link/diag.go).
var diagSectionNames = map[string]bool{"agent": true, "link": true, "apply": true, "preflight": true,
	"release": true, "versions": true, "system": true}

// diagSectionAliases maps the older hub-side names (wire.DiagAgentLog, ...) to the link's.
var diagSectionAliases = map[string]string{wire.DiagAgentLog: "agent", wire.DiagLinkLog: "link", wire.DiagApplyLog: "apply"}

// NormalizeDiagSections validates the requested sections and maps the *_log aliases
// to the names the link uses; duplicates are dropped. Empty stays empty (= all).
func NormalizeDiagSections(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if a, ok := diagSectionAliases[s]; ok {
			s = a
		}
		if !diagSectionNames[s] {
			return nil, fmt.Errorf("%w: unknown section %q", ErrInvalid, clipLog(s))
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}
