package link

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/delegate"
)

// Wiring of the root broker (privileged.go) into the run: `synus-priv` -> delegate socket op
// "privileged" -> Handler.Privileged -> approval_request (kind privileged, once/deny) -> respond
// frame -> PrivBroker.Resolve -> broker runs it -> result goes back to the waiting `synus-priv`.

// DefaultPrivSpool is where installed nodes queue broker requests.
const DefaultPrivSpool = "/var/spool/synus-broker"

const privRunWait = 10 * time.Minute // how long the broker may take after an approval

var privWires sync.Map // *Handler -> *privWire

type privWire struct {
	mu      sync.Mutex
	broker  *PrivBroker
	waiters map[string]*privWaiter // approval id -> the blocked synus-priv call
}

type privWaiter struct {
	taskID string
	ch     chan error // buffered 1: nil = approved and queued, ErrPrivDenied, ErrPrivUnknown...
}

func (h *Handler) privWire() *privWire {
	if v, ok := privWires.Load(h); ok {
		return v.(*privWire)
	}
	v, _ := privWires.LoadOrStore(h, &privWire{waiters: map[string]*privWaiter{}})
	return v.(*privWire)
}

// SetPrivBroker installs the broker (tests; production uses the default spool).
func (h *Handler) SetPrivBroker(b *PrivBroker) {
	w := h.privWire()
	w.mu.Lock()
	w.broker = b
	w.mu.Unlock()
}

// privBroker returns the broker when this node has one: the installed one, or the default spool
// when it exists (the installer creates it only if the broker units are installed).
func (h *Handler) privBroker() *PrivBroker {
	w := h.privWire()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broker == nil {
		spool := DefaultPrivSpool
		if s := strings.TrimSpace(os.Getenv("SYNUS_PRIV_SPOOL")); s != "" { // tests and the local harness
			spool = s
		}
		if fi, err := os.Stat(filepath.Join(spool, "requests")); err == nil && fi.IsDir() {
			w.broker = NewPrivBroker(spool)
		}
	}
	return w.broker
}

// privCaps announces CapPrivileged only when the broker spool exists.
func (h *Handler) privCaps() []string {
	if h.privBroker() != nil {
		return []string{CapPrivileged}
	}
	return nil
}

var errPrivNoBroker = errors.New("this server has no privileged broker installed (reinstall the node with the broker enabled)")

// Privileged implements delegate.PrivBroker. It blocks until the user answers the chat card and
// the broker has run the operation.
func (h *Handler) Privileged(ctx context.Context, taskID, verb string, args []string, data []byte) (delegate.PrivReply, error) {
	b := h.privBroker()
	if b == nil {
		return delegate.PrivReply{}, errPrivNoBroker
	}
	taskID, err := h.resolveTask(taskID)
	if err != nil {
		return delegate.PrivReply{}, err
	}
	t := h.getTask(taskID)
	if t == nil {
		return delegate.PrivReply{}, errDelegateUnknown
	}
	p, err := b.Prepare(PrivRequest{Verb: verb, Args: args, Data: data})
	if err != nil {
		return delegate.PrivReply{}, err
	}
	w := h.privWire()
	pw := &privWaiter{taskID: taskID, ch: make(chan error, 1)}
	w.mu.Lock()
	w.waiters[p.ID] = pw
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.waiters, p.ID)
		w.mu.Unlock()
	}()
	h.sendOrQueue(TypeEvent, event(t, KindApproval, structMap(p.ApprovalRequest(p.ID, "chat"))))
	h.send(TypeEvent, h.taskEvent(t, "waiting", ""))
	h.Log.Info("privileged operation awaiting approval", "task_id", taskID, "verb", verb, "request_id", p.ID)

	timer := time.NewTimer(privPendingTTL)
	defer timer.Stop()
	select {
	case err := <-pw.ch:
		switch {
		case err == nil:
		case errors.Is(err, ErrPrivDenied):
			return delegate.PrivReply{Status: "denied", Code: "denied", Msg: err.Error(), Exit: -1}, nil
		default:
			return delegate.PrivReply{Status: "error", Code: "expired", Msg: err.Error(), Exit: -1}, nil
		}
	case <-timer.C:
		return delegate.PrivReply{Status: "error", Code: "expired", Msg: "the user did not answer in time", Exit: -1}, nil
	case <-ctx.Done():
		return delegate.PrivReply{}, ctx.Err()
	}
	wctx, cancel := context.WithTimeout(ctx, privRunWait)
	defer cancel()
	res, err := b.Wait(wctx, p.ID)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return delegate.PrivReply{Status: "error", Code: "broker_timeout",
				Msg: "approved, but the broker did not report back (is synus-broker.path active?)", Exit: -1}, nil
		}
		return delegate.PrivReply{}, err
	}
	return delegate.PrivReply{Status: res.Status, Code: res.Code, Msg: res.Message, Exit: res.Exit, Output: truncate(res.Output, 64<<10)}, nil
}

// handlePrivRespond answers a respond frame for a privileged approval card; it reports false when
// the approval id is not a pending privileged request (the caller continues with the other kinds).
func (h *Handler) handlePrivRespond(f Frame, d RespondData) bool {
	w := h.privWire()
	w.mu.Lock()
	pw := w.waiters[d.ApprovalID]
	b := w.broker
	w.mu.Unlock()
	if pw == nil || b == nil {
		return false
	}
	if pw.taskID != d.TaskID {
		h.ack(f, errors.New("unknown approval_id"), nil)
		return true
	}
	var choice string
	switch d.Decision {
	case DecisionApprove:
		choice = firstNonEmpty(d.Choice, ChoiceOnce)
	case DecisionDeny:
		choice = ChoiceDeny
	default:
		h.ack(f, errors.New("decision must be approve or deny"), nil)
		return true
	}
	if choice != ChoiceOnce && choice != ChoiceDeny {
		// session / always are never valid for root actions; the card stays pending.
		h.ack(f, ErrPrivChoice, nil)
		return true
	}
	err := b.Resolve(d.ApprovalID, choice, f.ID)
	switch {
	case err == nil, errors.Is(err, ErrPrivDenied):
		pw.signal(err)
		h.ack(f, nil, nil)
	case errors.Is(err, ErrPrivChoice):
		h.ack(f, err, nil)
	case errors.Is(err, ErrPrivUnknown):
		pw.signal(err)
		h.ack(f, err, nil)
	default:
		// Could not queue (spool write failed): report to both sides.
		h.Log.Warn("privileged grant could not be queued", "error", err)
		pw.signal(errors.New("could not hand the request to the broker: " + strings.TrimSpace(err.Error())))
		h.ack(f, errors.New("could not hand the request to the broker"), nil)
	}
	return true
}

func (p *privWaiter) signal(err error) {
	select {
	case p.ch <- err:
	default:
	}
}
