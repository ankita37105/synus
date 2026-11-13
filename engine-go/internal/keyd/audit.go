package keyd

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// UseLogEntry is one credential use (table connector_use_log).
type UseLogEntry struct {
	ID          int64     `json:"id,omitempty"`
	UserID      string    `json:"user_id"`
	ConnectorID string    `json:"connector_id"`
	NodeID      string    `json:"node_id"` // "" = hub / cloud chat
	Tool        string    `json:"tool"`
	Purpose     string    `json:"purpose"`
	TaskID      string    `json:"task_id"`
	OK          bool      `json:"ok"`
	Code        string    `json:"code"`
	At          time.Time `json:"at"`
}

// Audit purposes beyond the token purposes.
const (
	LogLeasePut     = "lease_put"
	LogLeaseGet     = "lease_get"
	LogLeaseDrop    = "lease_drop"
	LogHubKeyUnwrap = "hubkey_unwrap"
	LogDEKRotate    = "dek_rotate"
	LogRevoke       = "connector_revoke"
	LogZKEnable     = "zk_enable"
	LogZKDisable    = "zk_disable"
)

// auditor writes UseLogEntry rows from a buffered channel so a slow database
// never delays a keyd reply by more than the enqueue attempt (KEYD.md 4.4).
type auditor struct {
	db    DB
	ch    chan auditItem
	drops atomic.Int64
	wg    sync.WaitGroup
}

type auditItem struct {
	e     UseLogEntry
	flush chan struct{}
}

func newAuditor(db DB) *auditor {
	a := &auditor{db: db, ch: make(chan auditItem, 1024)}
	a.wg.Add(1)
	go a.run()
	return a
}

func (a *auditor) run() {
	defer a.wg.Done()
	for it := range a.ch {
		if it.flush != nil {
			close(it.flush)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := a.db.AddUseLog(ctx, it.e); err != nil {
			log.Printf("keyd: audit write failed: %v", err)
		}
		cancel()
	}
}

func (a *auditor) add(e UseLogEntry) {
	t := time.NewTimer(50 * time.Millisecond)
	defer t.Stop()
	select {
	case a.ch <- auditItem{e: e}:
	case <-t.C:
		a.drops.Add(1)
	}
}

// flush blocks until every entry queued before the call is written.
func (a *auditor) flush() {
	done := make(chan struct{})
	a.ch <- auditItem{flush: done}
	<-done
}

func (a *auditor) close() {
	close(a.ch)
	a.wg.Wait()
}
