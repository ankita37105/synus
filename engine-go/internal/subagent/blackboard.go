package subagent

import (
	"fmt"

	"github.com/dgraph-io/ristretto"
)

// blackboard is the shared, size-bounded store sub-agent nodes use to pass
// their outputs to dependents. It is backed by Ristretto so a runaway swarm
// cannot grow memory without bound on a small VPS — least-valuable entries are
// evicted once MaxCost is reached.
type blackboard struct {
	cache *ristretto.Cache
}

// defaultCacheCap caps blackboard memory when the caller passes a non-positive
// cacheCap. Node outputs are small strings, so a few MB holds a large swarm.
const defaultCacheCap = 8 << 20 // 8 MiB

// blackboardCounters is the Ristretto admission-counter count: ~10x the expected
// maximum number of blackboard entries (one per DAG node).
const blackboardCounters = 10_000

func newBlackboard(cacheCap int64) (*blackboard, error) {
	if cacheCap <= 0 {
		cacheCap = defaultCacheCap
	}
	// NumCounters must be ~10x the expected number of ITEMS (not bytes): each
	// counter costs memory up front, so sizing it from the byte budget allocated
	// hundreds of MB per run. A swarm writes one entry per DAG node, so a few
	// thousand items is generous; MaxCost remains the byte budget.
	c, err := ristretto.NewCache(&ristretto.Config{
		NumCounters: blackboardCounters,
		MaxCost:     cacheCap,
		BufferItems: 64,
	})
	if err != nil {
		return nil, fmt.Errorf("init blackboard cache: %w", err)
	}
	return &blackboard{cache: c}, nil
}

// put stores a node's output under its id, charging the byte length as cost,
// then blocks until the write is applied so a dependent that starts next can
// read it back deterministically.
func (b *blackboard) put(nodeID, output string) {
	b.cache.Set(nodeID, output, int64(len(output)))
	b.cache.Wait()
}

// get returns a previously stored node output. The boolean is false if the
// entry was never written or has since been evicted.
func (b *blackboard) get(nodeID string) (string, bool) {
	v, ok := b.cache.Get(nodeID)
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func (b *blackboard) close() { b.cache.Close() }
