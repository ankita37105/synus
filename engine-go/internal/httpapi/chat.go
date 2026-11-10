package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
	"github.com/nexus/engine/internal/gateway"
)

// ---- OpenAI-compatible wire types ----

type oaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type oaiChatRequest struct {
	Model    string       `json:"model"`
	Messages []oaiMessage `json:"messages"`
	Stream   bool         `json:"stream"`
	// MaxTokens caps the completion; 0 means gateway.DefaultMaxTokens and
	// values above gateway.MaxMaxTokens are clamped (same as the gateway).
	MaxTokens int `json:"max_tokens,omitempty"`
	// ThreadID is a Nexus extension so chats attach to a sync thread; optional.
	ThreadID string `json:"thread_id,omitempty"`
}

type oaiUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type oaiChoice struct {
	Index        int         `json:"index"`
	Message      *oaiMessage `json:"message,omitempty"`
	Delta        *oaiMessage `json:"delta,omitempty"`
	FinishReason *string     `json:"finish_reason"`
}

type oaiChatResponse struct {
	ID      string      `json:"id"`
	Object  string      `json:"object"`
	Created int64       `json:"created"`
	Model   string      `json:"model"`
	Choices []oaiChoice `json:"choices"`
	Usage   *oaiUsage   `json:"usage,omitempty"`
}

// handleChatCompletions is the metered, OpenAI-compatible entrypoint. It
// resolves the request to the gateway (which selects BYOK vs. wholesale key),
// streams/accumulates the reply, debits credits by the returned cost, records
// usage, and persists both the prompt and reply into the sync log.
func (s *server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())

	var in oaiChatRequest
	if !decodeJSONLenient(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Model) == "" {
		writeErr(w, http.StatusBadRequest, "model is required")
		return
	}
	if len(in.Messages) == 0 {
		writeErr(w, http.StatusBadRequest, "messages must not be empty")
		return
	}

	maxOut := clampMaxOut(in.MaxTokens)

	// BYOK: if the user's key for this model's provider is their own, they pay
	// the provider directly and the gateway bills 0 — so no balance check and no
	// hold. Any resolve error (incl. not found) falls through to the metered
	// path; the gateway surfaces a genuinely missing key itself.
	byok := false
	if k, err := s.deps.Store.ResolveKey(r.Context(), userID, gateway.ProviderForModel(in.Model)); err == nil && k.Kind == "byok" {
		byok = true
	}

	var hold int64
	if !byok {
		// Reject at zero (or negative) balance before spending upstream tokens.
		bal, err := s.deps.Store.CreditBalance(r.Context(), userID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not read balance")
			return
		}
		if bal <= 0 {
			writeErr(w, http.StatusPaymentRequired, "insufficient credit balance")
			return
		}

		// Pre-authorize: atomically reserve a hold BEFORE spending upstream.
		// Store.Debit is conditional (WHERE balance >= amount), so this also
		// serializes concurrent requests — each must afford its own hold. The
		// hold is an upper bound on the real cost (estimated input + RAG
		// allowance + the full max_tokens output at the model's price) and is
		// settled against the metered cost after the call.
		hold = estimateHoldMicroUSD(in.Model, in.Messages, maxOut)
		if err := s.deps.Store.Debit(r.Context(), userID, hold); err != nil {
			writeErr(w, http.StatusPaymentRequired, "insufficient credit balance for estimated cost")
			return
		}
	}

	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		threadID = randomID("thr")
	}

	// Persist the latest user turn so history/threads reflect the prompt.
	userQuery := lastUserContent(in.Messages)
	s.persistMessage(r, userID, threadID, "user", userQuery)

	// RAG: retrieve prior context for this user turn and prepend it as a system
	// message. The hold above budgets ragAllowanceTokens for this block and
	// ragRetrieve caps its size to match. Nil-Embedder and empty results are
	// no-ops.
	msgs := in.Messages
	if ctxMsg := s.ragRetrieve(r.Context(), userID, userQuery); ctxMsg != "" {
		msgs = append([]oaiMessage{{Role: "system", Content: ctxMsg}}, msgs...)
	}

	// Build the gateway request.
	req := contracts.ChatRequest{
		Model:     in.Model,
		Stream:    in.Stream,
		UserID:    userID,
		Messages:  toContractMessages(msgs, threadID),
		MaxTokens: maxOut,
	}

	respID := randomID("chatcmpl")
	created := time.Now().Unix()

	var builder strings.Builder
	var onDelta func(string)

	if in.Stream {
		flusher, ok := w.(http.Flusher)
		if !ok {
			if hold > 0 {
				_ = s.deps.Store.AddCredit(context.WithoutCancel(r.Context()), userID, hold)
			}
			writeErr(w, http.StatusInternalServerError, "streaming unsupported")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		onDelta = func(text string) {
			builder.WriteString(text)
			chunk := oaiChatResponse{
				ID: respID, Object: "chat.completion.chunk", Created: created, Model: in.Model,
				Choices: []oaiChoice{{Index: 0, Delta: &oaiMessage{Content: text}}},
			}
			writeSSE(w, chunk)
			flusher.Flush()
		}
	} else {
		onDelta = func(text string) { builder.WriteString(text) }
	}

	usage, gwErr := s.deps.Gateway.Chat(r.Context(), req, onDelta)

	// Everything from here on is settlement/bookkeeping and must complete even
	// if the client disconnected (which cancels r.Context()).
	bg := context.WithoutCancel(r.Context())
	pr := r.WithContext(bg)

	if gwErr != nil {
		if partial := builder.String(); partial == "" {
			// Nothing was produced upstream — refund the full hold.
			if hold > 0 {
				if err := s.deps.Store.AddCredit(bg, userID, hold); err != nil {
					log.Printf("chat: hold refund failed user=%s amount=%d: %v", userID, hold, err)
				}
			}
		} else {
			// Output was already produced (client disconnect mid-stream, or the
			// upstream died part-way): those tokens were spent, so charge an
			// estimate for them and refund the rest of the hold.
			inTok := estimateInputTokens(msgs)
			outTok := (len(partial) + 3) / 4
			var charge int64
			if !byok {
				charge = gateway.EstimateMicroUSD(in.Model, inTok, outTok)
			}
			s.settle(bg, userID, hold, charge)
			_ = s.deps.Store.RecordUsage(bg, contracts.Usage{
				ID: randomID("use"), UserID: userID, Model: in.Model,
				InTok: inTok, OutTok: outTok, CostMicroUSD: charge, At: time.Now(),
			})
			s.persistMessage(pr, userID, threadID, "assistant", partial)
		}
		if in.Stream {
			// Stream already started: surface the error as a final SSE frame.
			writeSSEError(w, gwErr.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, "gateway error: "+gwErr.Error())
		return
	}

	reply := builder.String()

	// RAG: index this exchange so future turns can retrieve it. No-op without an
	// Embedder; failures are non-fatal (never block the reply on indexing).
	s.ragIngest(bg, userID, threadID, userQuery, reply)

	// Settle the pre-authorized hold against the real metered cost.
	actual := usage.CostMicroUSD
	if actual < 0 {
		actual = 0
	}
	s.settle(bg, userID, hold, actual)
	usage.ID = randomID("use")
	usage.UserID = userID
	if usage.Model == "" {
		usage.Model = in.Model
	}
	if usage.At.IsZero() {
		usage.At = time.Now()
	}
	_ = s.deps.Store.RecordUsage(bg, usage)

	// Persist the assistant reply into the sync log.
	s.persistMessage(pr, userID, threadID, "assistant", reply)

	if in.Stream {
		// Terminal usage frame + OpenAI sentinel.
		stop := "stop"
		final := oaiChatResponse{
			ID: respID, Object: "chat.completion.chunk", Created: created, Model: in.Model,
			Choices: []oaiChoice{{Index: 0, Delta: &oaiMessage{}, FinishReason: &stop}},
			Usage:   &oaiUsage{CompletionTokens: usage.OutTok, PromptTokens: usage.InTok, TotalTokens: usage.InTok + usage.OutTok},
		}
		writeSSE(w, final)
		fmt.Fprint(w, "data: [DONE]\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}

	stop := "stop"
	writeJSON(w, http.StatusOK, oaiChatResponse{
		ID: respID, Object: "chat.completion", Created: created, Model: in.Model,
		Choices: []oaiChoice{{
			Index:        0,
			Message:      &oaiMessage{Role: "assistant", Content: reply},
			FinishReason: &stop,
		}},
		Usage: &oaiUsage{
			PromptTokens:     usage.InTok,
			CompletionTokens: usage.OutTok,
			TotalTokens:      usage.InTok + usage.OutTok,
		},
	})
}

// persistMessage saves a message and appends a "message" sync event (fanning it
// out live when a publisher is wired), so web + Android stay in sync.
func (s *server) persistMessage(r *http.Request, userID, threadID, role, content string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	msgID := randomID("msg")
	now := time.Now()
	_ = s.deps.Store.SaveMessage(r.Context(), userID, contracts.Message{
		ID: msgID, ThreadID: threadID, Role: role, Content: content, CreatedAt: now,
	})
	payload, _ := json.Marshal(messagePayload{
		MessageID: msgID, ThreadID: threadID, Role: role, Content: content, CreatedAt: now.Unix(),
	})
	s.appendAndPublish(r, userID, contracts.SyncEvent{
		ThreadID: threadID, Kind: "message", Payload: payload, CreatedAt: now,
	})
}

func toContractMessages(in []oaiMessage, threadID string) []contracts.Message {
	out := make([]contracts.Message, 0, len(in))
	now := time.Now()
	for _, m := range in {
		out = append(out, contracts.Message{
			ThreadID: threadID, Role: m.Role, Content: m.Content, CreatedAt: now,
		})
	}
	return out
}

// ragAllowanceTokens is the input-token budget reserved in the hold for the RAG
// context block that is prepended AFTER the hold is taken. ragRetrieve caps its
// output at ragMaxChars so the block stays within this allowance.
const ragAllowanceTokens = 2000

// clampMaxOut mirrors the gateway's output cap so the hold is sized against
// exactly the max_tokens the upstream call will be allowed to produce.
func clampMaxOut(n int) int {
	if n <= 0 {
		return gateway.DefaultMaxTokens
	}
	if n > gateway.MaxMaxTokens {
		return gateway.MaxMaxTokens
	}
	return n
}

// estimateInputTokens is a deliberately conservative prompt-token estimate:
// ~3 bytes per token (over-counts English, roughly right for multi-byte
// scripts) plus per-message framing and a small fixed overhead.
func estimateInputTokens(msgs []oaiMessage) int {
	tok := 16
	for _, m := range msgs {
		tok += (len(m.Content)+2)/3 + 4
	}
	return tok
}

// estimateHoldMicroUSD returns the pre-authorization hold for a chat request:
// the model's price (gateway pricing table) for the estimated input plus the
// RAG allowance, and the full clamped max_tokens output. Because the gateway
// caps output at maxOut and RAG context is capped at the allowance, this is an
// upper bound on the metered cost; any residual gap is handled by settle.
func estimateHoldMicroUSD(model string, msgs []oaiMessage, maxOut int) int64 {
	hold := gateway.EstimateMicroUSD(model, estimateInputTokens(msgs)+ragAllowanceTokens, clampMaxOut(maxOut))
	if hold < 1000 { // floor at $0.001 so the hold is always meaningful
		hold = 1000
	}
	return hold
}

// settle reconciles a pre-authorized hold against the real charge. ctx must be
// non-cancelable so settlement survives client disconnects.
//
//   - charge < hold: refund the unused portion.
//   - charge > hold: debit the remainder; if the user cannot cover it, drain
//     whatever balance remains (to zero) and log the unrecovered shortfall.
func (s *server) settle(ctx context.Context, userID string, hold, charge int64) {
	switch {
	case charge < hold:
		if err := s.deps.Store.AddCredit(ctx, userID, hold-charge); err != nil {
			log.Printf("chat: refund failed user=%s amount=%d: %v", userID, hold-charge, err)
		}
	case charge > hold:
		extra := charge - hold
		if err := s.deps.Store.Debit(ctx, userID, extra); err == nil {
			return
		}
		var drained int64
		if bal, err := s.deps.Store.CreditBalance(ctx, userID); err == nil && bal > 0 {
			amt := bal
			if amt > extra {
				amt = extra
			}
			if err := s.deps.Store.Debit(ctx, userID, amt); err == nil {
				drained = amt
			}
		}
		log.Printf("chat: undercharge user=%s cost=%d hold=%d drained=%d shortfall=%d",
			userID, charge, hold, drained, extra-drained)
	}
}

func lastUserContent(msgs []oaiMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

func writeSSE(w http.ResponseWriter, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "data: %s\n\n", b)
}

func writeSSEError(w http.ResponseWriter, msg string) {
	b, _ := json.Marshal(map[string]any{"error": map[string]string{"message": msg}})
	fmt.Fprintf(w, "data: %s\n\n", b)
	fmt.Fprint(w, "data: [DONE]\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}
