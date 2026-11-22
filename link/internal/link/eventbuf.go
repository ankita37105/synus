package link

// Ring buffer for stream events while the hub connection is down.
//
// Terminal frames (task_update, message, approvals) go through sendOrQueue and are always kept.
// High-volume stream events (deltas, steps) used to be dropped while disconnected; they now wait
// in h.pending, in order, bounded by maxBufferedStream: when the buffer is full the oldest stream
// event is dropped (the final message carries the full output anyway), and consecutive deltas of
// one message are merged so a long disconnect costs memory proportional to the text, not to the
// number of chunks.

// StreamBufferEnv overrides maxBufferedStream (contract 6.2: default 512, was 128).
const StreamBufferEnv = "SYNUS_LINK_STREAM_BUFFER"

// maxMergedDelta bounds one merged delta so a flush stays well below the hub frame limit.
const maxMergedDelta = 32 << 10

var (
	// maxBufferedStream bounds how many stream events wait for a reconnect.
	maxBufferedStream = rqInt(StreamBufferEnv, 512)
	// maxPendingFrames bounds h.pending as a whole: the stream budget plus room for terminal frames.
	maxPendingFrames = maxBufferedStream + 512
)

// streamEvent marks a droppable stream event in h.pending (it marshals as a plain JSON object).
type streamEvent map[string]any

// sendStream sends a droppable stream event, or buffers it while there is no connection.
func (h *Handler) sendStream(ev map[string]any) {
	// Ordering: while frames wait for a reconnect, new ones queue behind them even if a connection
	// came back in between; FlushPending drains the queue first.
	h.mu.Lock()
	queued := len(h.pending) > 0
	h.mu.Unlock()
	if !queued && h.send(TypeEvent, ev) {
		return
	}
	h.bufferStream(ev)
}

func (h *Handler) bufferStream(ev map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if merged := mergeDelta(h.pending, ev); merged {
		return
	}
	count := 0
	for _, p := range h.pending {
		if _, ok := p.data.(streamEvent); ok {
			count++
		}
	}
	for count >= maxBufferedStream {
		for i, p := range h.pending {
			if _, ok := p.data.(streamEvent); ok {
				h.pending = append(h.pending[:i:i], h.pending[i+1:]...)
				count--
				break
			}
		}
	}
	if len(h.pending) < maxPendingFrames {
		h.pending = append(h.pending, pendingFrame{TypeEvent, streamEvent(ev)})
	}
}

// mergeDelta appends ev's text to the last buffered delta of the same task and message.
func mergeDelta(q []pendingFrame, ev map[string]any) bool {
	if ev["kind"] != KindDelta || len(q) == 0 {
		return false
	}
	last, ok := q[len(q)-1].data.(streamEvent)
	if !ok || last["kind"] != KindDelta || last["task_id"] != ev["task_id"] {
		return false
	}
	lp, _ := last["payload"].(map[string]any)
	np, _ := ev["payload"].(map[string]any)
	if lp == nil || np == nil || lp["message_id"] != np["message_id"] {
		return false
	}
	lt, _ := lp["text"].(string)
	nt, _ := np["text"].(string)
	if len(lt)+len(nt) > maxMergedDelta {
		return false
	}
	lp["text"] = lt + nt
	return true
}
