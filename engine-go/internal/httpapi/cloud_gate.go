package httpapi

import (
	"context"
	"encoding/json"

	"github.com/synus/hub/internal/connectortools"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/review"
)

// cloudConnectorGate is cloudagent.Config.ConnectorGate: the same per-bot
// decision as a node's connector call (mcpCall + connectorGate), so a bot's
// block list, connector access and reviewer also hold on Synus cloud runs.
func (s *server) cloudConnectorGate(ctx context.Context, task contracts.Task, tool connectortools.Tool, args []byte) (bool, string, error) {
	id := connectortools.NodeIdentity{UserID: task.UserID, NodeID: task.NodeID}
	if pol := s.botPolicyFor(ctx, task.UserID, task.NodeID, task, true); pol != nil {
		if why := pol.connectorRefusal(tool); why != "" {
			s.logReview(ctx, pol, contracts.ReviewEntry{Tool: tool.Name, Summary: "Use " + tool.Name, ArgsDigest: review.ArgsDigest(args),
				Verdict: contracts.VerdictDeny, Source: contracts.ReviewByConnector, Reason: why, Where: "hub"})
			return false, "", refusal(why)
		}
	}
	if !tool.SideEffect {
		return false, "", nil
	}
	ask, summary, _, err := s.connectorGate(ctx, id, task, true, tool, json.RawMessage(args))
	return ask, summary, err
}

type refusal string

func (r refusal) Error() string { return string(r) }
