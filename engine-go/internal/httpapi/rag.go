package httpapi

import (
	"context"
	"strings"
	"unicode/utf8"
)

// ragTopK is how many prior chunks we fold into a chat turn's context.
const ragTopK = 5

// ragMaxChars caps the retrieved context block (in bytes). At the hold's
// conservative ~3 bytes/token estimate this stays under ragAllowanceTokens
// (minus per-message framing), keeping the pre-authorization an upper bound.
const ragMaxChars = 3 * (ragAllowanceTokens - 50)

// ragRetrieve embeds the user's latest message, runs the per-user hybrid
// (vector + keyword) search, and returns a system-message block of the most
// relevant prior context — or "" when RAG is unavailable or finds nothing.
//
// Guards: a nil Embedder, a blank query, an embed error, or an empty result set
// all return "" so the caller sends the conversation unchanged.
func (s *server) ragRetrieve(ctx context.Context, userID, query string) string {
	if s.deps.Embedder == nil || strings.TrimSpace(query) == "" {
		return ""
	}
	embs, err := s.deps.Embedder.Embed(ctx, []string{query})
	if err != nil || len(embs) == 0 {
		return ""
	}
	chunks, err := s.deps.Store.HybridSearch(ctx, userID, query, embs[0], ragTopK)
	if err != nil || len(chunks) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Relevant context from earlier conversations:\n")
	for _, c := range chunks {
		body := strings.TrimSpace(c.Body)
		if body == "" {
			continue
		}
		b.WriteString("- ")
		b.WriteString(body)
		b.WriteString("\n")
	}
	out := strings.TrimSpace(b.String())
	// If every chunk was blank the block degenerates to just the header; drop it.
	if out == "Relevant context from earlier conversations:" {
		return ""
	}
	// Cap the block so it fits inside the hold's ragAllowanceTokens budget (the
	// hold is taken before retrieval). Cut on a rune boundary.
	if len(out) > ragMaxChars {
		cut := ragMaxChars
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = out[:cut]
	}
	return out
}

// ragIngest stores the (user, assistant) exchange as a retrievable chunk for
// future turns. Best-effort: a nil Embedder, an embed error, or a store error
// are swallowed so indexing never blocks or fails a reply.
func (s *server) ragIngest(ctx context.Context, userID, threadID, userText, assistantText string) {
	if s.deps.Embedder == nil {
		return
	}
	body := strings.TrimSpace(userText)
	if a := strings.TrimSpace(assistantText); a != "" {
		if body != "" {
			body += "\n\n"
		}
		body += a
	}
	if body == "" {
		return
	}
	embs, err := s.deps.Embedder.Embed(ctx, []string{body})
	if err != nil || len(embs) == 0 {
		return
	}
	_ = s.deps.Store.UpsertChunk(ctx, userID, randomID("chk"), threadID, body, embs[0])
}
