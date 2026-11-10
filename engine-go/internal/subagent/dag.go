package subagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nexus/engine/internal/contracts"
)

// wireDAG is the JSON shape we ask the planner LLM to emit. It mirrors
// contracts.DAG but with snake_case tags and a tolerant decoder so a model's
// output maps cleanly onto our domain type.
type wireDAG struct {
	Nodes []wireNode `json:"nodes"`
}

type wireNode struct {
	ID        string   `json:"id"`
	Goal      string   `json:"goal"`
	Model     string   `json:"model"`
	DependsOn []string `json:"depends_on"`
}

// parseDAG extracts a contracts.DAG from arbitrary model output. Models often
// wrap JSON in prose or ```json fences, so we isolate the outermost object
// before decoding. A returned error means the caller should fall back.
func parseDAG(raw, goal string) (contracts.DAG, error) {
	js := extractJSONObject(raw)
	if js == "" {
		return contracts.DAG{}, errors.New("no JSON object found in planner output")
	}

	var w wireDAG
	if err := json.Unmarshal([]byte(js), &w); err != nil {
		return contracts.DAG{}, fmt.Errorf("decode planner DAG: %w", err)
	}
	if len(w.Nodes) == 0 {
		return contracts.DAG{}, errors.New("planner returned an empty DAG")
	}

	d := contracts.DAG{Nodes: make([]contracts.DAGNode, 0, len(w.Nodes))}
	for i, n := range w.Nodes {
		id := strings.TrimSpace(n.ID)
		if id == "" {
			id = fmt.Sprintf("n%d", i+1)
		}
		g := strings.TrimSpace(n.Goal)
		if g == "" {
			g = goal
		}
		d.Nodes = append(d.Nodes, contracts.DAGNode{
			ID:        id,
			Goal:      g,
			Model:     strings.TrimSpace(n.Model),
			DependsOn: cleanDeps(n.DependsOn),
		})
	}

	if err := validateDAG(d); err != nil {
		return contracts.DAG{}, err
	}
	return d, nil
}

// cleanDeps drops empty/whitespace dependency ids while preserving order.
func cleanDeps(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, d := range in {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// extractJSONObject returns the substring from the first '{' to its matching
// '}', ignoring braces inside JSON string literals. Returns "" if unbalanced.
func extractJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth := 0
	inStr := false
	esc := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}

// fallbackDAG is the deterministic single-node plan used whenever planning
// fails. It guarantees Plan always returns a runnable DAG.
func fallbackDAG(goal string) contracts.DAG {
	return contracts.DAG{
		Nodes: []contracts.DAGNode{{
			ID:   "root",
			Goal: strings.TrimSpace(goal),
		}},
	}
}

// validateDAG enforces the invariants Run relies on: unique ids, dependencies
// that reference real nodes, no self-edges, and acyclicity. Without this a
// malformed plan could deadlock the Run goroutines.
func validateDAG(d contracts.DAG) error {
	if len(d.Nodes) == 0 {
		return errors.New("dag has no nodes")
	}

	index := make(map[string]int, len(d.Nodes))
	for i, n := range d.Nodes {
		if n.ID == "" {
			return fmt.Errorf("node %d has an empty id", i)
		}
		if _, dup := index[n.ID]; dup {
			return fmt.Errorf("duplicate node id %q", n.ID)
		}
		index[n.ID] = i
	}

	for _, n := range d.Nodes {
		for _, dep := range n.DependsOn {
			if dep == n.ID {
				return fmt.Errorf("node %q depends on itself", n.ID)
			}
			if _, ok := index[dep]; !ok {
				return fmt.Errorf("node %q depends on unknown node %q", n.ID, dep)
			}
		}
	}

	if cyc := findCycle(d, index); cyc != "" {
		return fmt.Errorf("dag has a dependency cycle involving %q", cyc)
	}
	return nil
}

// findCycle returns the id of a node on a dependency cycle, or "" if the graph
// is acyclic, via iterative DFS over the DependsOn edges.
func findCycle(d contracts.DAG, index map[string]int) string {
	const (
		white = 0 // unvisited
		gray  = 1 // on the current DFS stack
		black = 2 // fully explored
	)
	color := make([]int, len(d.Nodes))

	var visit func(i int) string
	visit = func(i int) string {
		color[i] = gray
		for _, dep := range d.Nodes[i].DependsOn {
			j := index[dep]
			switch color[j] {
			case gray:
				return d.Nodes[j].ID
			case white:
				if c := visit(j); c != "" {
					return c
				}
			}
		}
		color[i] = black
		return ""
	}

	for i := range d.Nodes {
		if color[i] == white {
			if c := visit(i); c != "" {
				return c
			}
		}
	}
	return ""
}
