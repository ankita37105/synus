// Package subagent implements contracts.Supervisor: it plans a goal into a
// directed acyclic graph of sub-agent nodes and executes that graph as bounded
// goroutines, sharing node outputs through an in-memory Ristretto blackboard and
// streaming progress back to the caller as contracts.SyncEvents.
//
// It is deliberately lightweight: no external coordinator, no message broker.
// Concurrency is capped by a semaphore so a fan-out swarm cannot exhaust a small
// (2 vCPU / 4 GB) VPS, matching the single-box deployment model.
package subagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/nexus/engine/internal/contracts"
)

// maxConcurrency bounds how many sub-agent nodes execute at once, regardless of
// DAG width, to protect a 4 GB VPS from a wide fan-out.
const maxConcurrency = 8

// defaultModel is used for planning and for any node the planner left without an
// explicit model. It is a small, cheap model suitable for a modest box.
const defaultModel = "gpt-4o-mini"

// supervisor is the concrete contracts.Supervisor. It holds only the gateway and
// the blackboard cap; per-run state lives inside Run so a single supervisor can
// serve many concurrent goals.
type supervisor struct {
	gw       contracts.Gateway
	cacheCap int64
}

// New constructs a Supervisor. gw is used both to plan DAGs and to execute each
// node; cacheCap bounds the shared blackboard in bytes (<=0 selects a default).
func New(gw contracts.Gateway, cacheCap int64) (contracts.Supervisor, error) {
	if gw == nil {
		return nil, errors.New("subagent: nil gateway")
	}
	return &supervisor{gw: gw, cacheCap: cacheCap}, nil
}

// Plan asks the gateway's LLM to decompose goal into a JSON DAG. Any failure —
// transport error, non-JSON output, or an invalid graph — degrades gracefully to
// a deterministic single-node DAG so the caller always receives a runnable plan.
func (s *supervisor) Plan(ctx context.Context, goal string) (contracts.DAG, error) {
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return contracts.DAG{}, errors.New("subagent: empty goal")
	}

	req := contracts.ChatRequest{
		Model: defaultModel,
		Messages: []contracts.Message{
			{Role: "system", Content: plannerSystemPrompt},
			{Role: "user", Content: "GOAL:\n" + goal},
		},
	}

	var sb strings.Builder
	_, err := s.gw.Chat(ctx, req, func(text string) { sb.WriteString(text) })
	if err != nil {
		return fallbackDAG(goal), nil
	}

	d, err := parseDAG(sb.String(), goal)
	if err != nil {
		return fallbackDAG(goal), nil
	}
	return d, nil
}

// Run executes d. Each node runs in its own goroutine that first waits for every
// dependency to finish, then (under a concurrency semaphore) calls the gateway
// with its goal plus upstream outputs. Outputs flow to dependents via the
// blackboard; progress flows to emit as SyncEvents. A node whose dependency
// failed is skipped. Run blocks until all nodes settle and returns the joined
// error of every failed node (nil if all succeeded).
func (s *supervisor) Run(ctx context.Context, userID string, d contracts.DAG, emit func(contracts.SyncEvent)) error {
	if err := validateDAG(d); err != nil {
		return fmt.Errorf("subagent: %w", err)
	}

	bb, err := newBlackboard(s.cacheCap)
	if err != nil {
		return err
	}
	defer bb.close()

	em := newEmitter(emit)

	// Per-node coordination, keyed by node position. done[i] is closed when
	// node i settles; succeeded[i] records whether it produced output. A node
	// writes only its own slice element (distinct indices never alias) strictly
	// before closing its own done channel, and dependents read that element only
	// after receiving on the channel, so the close provides the happens-before
	// edge — no mutex is needed for succeeded.
	index := make(map[string]int, len(d.Nodes))
	for i, n := range d.Nodes {
		index[n.ID] = i
	}
	done := make([]chan struct{}, len(d.Nodes))
	succeeded := make([]bool, len(d.Nodes))
	for i := range d.Nodes {
		done[i] = make(chan struct{})
	}

	// Concurrency gate, sized to the smaller of the cap and the node count.
	limit := maxConcurrency
	if len(d.Nodes) < limit {
		limit = len(d.Nodes)
	}
	sema := make(chan struct{}, limit)

	var (
		errMu   sync.Mutex
		runErrs []error
		wg      sync.WaitGroup
	)
	recordErr := func(e error) {
		errMu.Lock()
		runErrs = append(runErrs, e)
		errMu.Unlock()
	}

	for i, node := range d.Nodes {
		wg.Add(1)
		go func(self int, n contracts.DAGNode) {
			defer wg.Done()
			defer close(done[self])

			// Wait for all dependencies, honoring cancellation.
			depsOK := true
			for _, dep := range n.DependsOn {
				di := index[dep]
				select {
				case <-done[di]:
					if !succeeded[di] {
						depsOK = false
					}
				case <-ctx.Done():
					em.status(n.ID, n.Goal, stateSkipped, ctx.Err().Error())
					recordErr(fmt.Errorf("node %q: %w", n.ID, ctx.Err()))
					return
				}
			}

			if !depsOK {
				em.status(n.ID, n.Goal, stateSkipped, "an upstream dependency failed")
				recordErr(fmt.Errorf("node %q skipped: upstream dependency failed", n.ID))
				return
			}

			// Acquire a concurrency slot (or bail on cancellation).
			select {
			case sema <- struct{}{}:
			case <-ctx.Done():
				em.status(n.ID, n.Goal, stateSkipped, ctx.Err().Error())
				recordErr(fmt.Errorf("node %q: %w", n.ID, ctx.Err()))
				return
			}
			defer func() { <-sema }()

			em.status(n.ID, n.Goal, stateRunning, "")

			out, err := s.runNode(ctx, userID, n, bb, em)
			if err != nil {
				em.status(n.ID, n.Goal, stateError, err.Error())
				recordErr(fmt.Errorf("node %q: %w", n.ID, err))
				return
			}

			bb.put(n.ID, out)
			succeeded[self] = true
			em.status(n.ID, n.Goal, stateDone, "")
		}(i, node)
	}

	wg.Wait()
	return errors.Join(runErrs...)
}

// runNode executes one sub-agent node: it assembles a prompt from the node goal
// and its dependencies' outputs, calls the gateway, streams each delta to the
// emitter, and returns the node's full accumulated output.
func (s *supervisor) runNode(ctx context.Context, userID string, n contracts.DAGNode, bb *blackboard, em emitter) (string, error) {
	model := n.Model
	if strings.TrimSpace(model) == "" {
		model = defaultModel
	}

	msgs := []contracts.Message{{Role: "system", Content: nodeSystemPrompt}}
	if ctxMsg := dependencyContext(n, bb); ctxMsg != "" {
		msgs = append(msgs, contracts.Message{Role: "user", Content: ctxMsg})
	}
	msgs = append(msgs, contracts.Message{Role: "user", Content: "TASK:\n" + n.Goal})

	req := contracts.ChatRequest{
		Model:    model,
		Messages: msgs,
		Stream:   true,
		UserID:   userID,
	}

	var out strings.Builder
	_, err := s.gw.Chat(ctx, req, func(text string) {
		out.WriteString(text)
		em.delta(n.ID, text)
	})
	if err != nil {
		return "", err
	}
	return out.String(), nil
}

// dependencyContext renders upstream node outputs into a single context message,
// or "" when the node has no dependencies (or their outputs were evicted).
func dependencyContext(n contracts.DAGNode, bb *blackboard) string {
	if len(n.DependsOn) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Context from completed upstream sub-agents:\n")
	wrote := false
	for _, dep := range n.DependsOn {
		if out, ok := bb.get(dep); ok {
			fmt.Fprintf(&sb, "\n--- output of %s ---\n%s\n", dep, out)
			wrote = true
		}
	}
	if !wrote {
		return ""
	}
	return sb.String()
}

const plannerSystemPrompt = `You are a planning module that decomposes a goal into a small directed acyclic graph (DAG) of sub-agent tasks.
Respond with ONLY a JSON object, no prose, in exactly this shape:
{"nodes":[{"id":"n1","goal":"...","model":"","depends_on":[]},{"id":"n2","goal":"...","model":"","depends_on":["n1"]}]}
Rules:
- Use 1 to 8 nodes. Prefer fewer; only split work that genuinely parallelizes or has a real dependency.
- "id" values are short and unique. "depends_on" lists ids of nodes whose output this node needs.
- The graph MUST be acyclic. Leave "model" as an empty string unless a specific model is required.
- Each "goal" is a concrete, self-contained instruction for one sub-agent.`

const nodeSystemPrompt = `You are a focused sub-agent working on one task within a larger plan.
Use any provided upstream context. Produce a complete, concise result for your assigned task only.`
