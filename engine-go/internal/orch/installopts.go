package orch

import (
	"context"
	"sync"

	"github.com/synus/hub/internal/contracts"
)

// installOptsMu serialises read-modify-write of a node's install_opts, so a
// concurrent change (e.g. the accept-delegations switch) is never overwritten
// by an installer report or a retry that read the row earlier.
var installOptsMu sync.Mutex

// UpdateInstallOpts re-reads the node under a lock, lets fn change its install
// options, and writes them together with extra (whose InstallOpts is ignored).
// It returns the stored node. fn works on the freshest stored value, so fields it
// does not touch (NoDelegations in particular) keep their current setting.
func (o *Orch) UpdateInstallOpts(ctx context.Context, userID, nodeID string, fn func(*contracts.InstallOpts), extra contracts.NodePatch) (contracts.Node, error) {
	installOptsMu.Lock()
	defer installOptsMu.Unlock()
	n, err := o.st.GetNode(ctx, userID, nodeID)
	if err != nil {
		return contracts.Node{}, err
	}
	opts := n.InstallOpts
	if fn != nil {
		fn(&opts)
	}
	extra.InstallOpts = &opts
	return o.st.UpdateNode(ctx, userID, nodeID, extra)
}
