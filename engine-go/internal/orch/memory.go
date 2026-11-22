package orch

import (
	"context"
	"errors"
	"log"
	"strings"
	"unicode"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Memory sizing. The run context's memory section is capped at ~6 KB of text.
const (
	memoryBudgetBytes = 6000
	memorySearchK     = 12
	snippetMaxRunes   = 1200
	indexMaxRunes     = 3000
	queryMaxRunes     = 600
	queryMaxTerms     = 24

	chunkMsgPrefix = "msg:"
	chunkSumPrefix = "sum:"
)

// stopWords are dropped from memory queries: with OR semantics they would match
// almost every stored message.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for are but not you all any can had her was one our out has have how its let may new now old see two way who did get him his put say she too use that this with from they will what when where which would there their about could should please then them these those been being into than your more some such only over also just like make made does done each other after before because while shall might must very much many most both here`) {
		stopWords[w] = true
	}
}

// keywordQuery reduces free text to a short list of distinctive words for the
// full-text half of the memory search (words under 3 letters are noise).
func keywordQuery(text string) string {
	words := strings.FieldsFunc(clip(text, queryMaxRunes), func(r rune) bool {
		return !(r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	seen := map[string]bool{}
	var out []string
	for _, w := range words {
		lw := strings.ToLower(w)
		if len([]rune(lw)) < 3 || seen[lw] || stopWords[lw] {
			continue
		}
		seen[lw] = true
		out = append(out, lw)
		if len(out) == queryMaxTerms {
			break
		}
	}
	return strings.Join(out, " ")
}

// maxContextServers caps run.context.servers (docs/autonomy-contract.md 6.3).
const maxContextServers = 100

// BuildContext assembles run.context for a user: the most relevant memory
// (messages and task summaries of ANY server/thread, capped ~6 KB), the project
// and the user's servers. exclude lists chunk ids already present in the run's
// own message history.
func (o *Orch) BuildContext(ctx context.Context, userID, query, projectID string, exclude map[string]bool) wire.RunContext {
	rc := wire.RunContext{Memory: o.recall(ctx, userID, query, exclude), Servers: []wire.ServerRef{}}
	if projectID != "" {
		if p, err := o.st.GetProject(ctx, userID, projectID); err == nil {
			rc.Project = &wire.ProjectRef{ID: p.ID, Name: p.Name, Slug: p.Slug}
		}
	}
	if nodes, err := o.st.ListNodes(ctx, userID); err == nil {
		var meta map[string]contracts.NodeFleet
		if f := o.Fleet(); f != nil {
			meta, _ = f.fs.ListNodeFleet(ctx, userID)
		}
		for _, n := range nodes {
			if len(rc.Servers) >= maxContextServers {
				break
			}
			ref := wire.ServerRef{ID: n.ID, Name: n.Name, Status: n.Status, Tags: meta[n.ID].Tags, Role: meta[n.ID].Role}
			if c, ok := o.capacityOf(n.ID); ok && c.MaxRuns > 0 {
				free := max(c.FreeRuns(), 0)
				ref.FreeSlots = &free
			}
			rc.Servers = append(rc.Servers, ref)
		}
	}
	return rc
}

// recall runs the hybrid memory search (vectors when an embedder works,
// full-text otherwise) and packs the hits into the byte budget.
func (o *Orch) recall(ctx context.Context, userID, query string, exclude map[string]bool) []wire.MemorySnippet {
	out := []wire.MemorySnippet{}
	q := keywordQuery(query)
	if q == "" {
		return out
	}
	emb := o.embed(ctx, clip(query, queryMaxRunes))
	chunks, err := o.st.HybridSearch(ctx, userID, q, emb, memorySearchK+len(exclude))
	if err != nil {
		log.Printf("orch: memory search: %v", err)
		return out
	}
	used := 0
	for _, c := range chunks {
		if exclude[c.ID] {
			continue
		}
		text := clip(c.Body, snippetMaxRunes)
		if text == "" {
			continue
		}
		src := "message"
		if strings.HasPrefix(c.ID, chunkSumPrefix) {
			src = "task_summary"
		}
		if used+len(text) > memoryBudgetBytes {
			// Keep what fits of the first overflowing snippet, then stop.
			if room := memoryBudgetBytes - used; room > 200 {
				out = append(out, wire.MemorySnippet{Source: src, Text: cutBytes(text, room)})
			}
			break
		}
		used += len(text)
		out = append(out, wire.MemorySnippet{Source: src, Text: text})
		if len(out) == memorySearchK {
			break
		}
	}
	return out
}

// cutBytes cuts s to at most n bytes on a rune boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// embed returns the query vector, or nil when there is no embedder or it fails
// (memory then runs on full-text only).
func (o *Orch) embed(ctx context.Context, text string) []float32 {
	if o.emb == nil || strings.TrimSpace(text) == "" {
		return nil
	}
	v, err := o.emb.Embed(ctx, []string{text})
	if err != nil || len(v) == 0 {
		return nil
	}
	return v[0]
}

// ---- indexing ----

// IndexMessage adds a chat message to the user's memory (idempotent per message id).
func (o *Orch) IndexMessage(ctx context.Context, userID string, m contracts.Message) {
	if m.Role != "user" && m.Role != "assistant" {
		return
	}
	text := clip(m.Content, indexMaxRunes)
	if text == "" {
		return
	}
	body := m.Role + ": " + text
	o.upsert(ctx, userID, chunkMsgPrefix+m.ID, m.ThreadID, body)
}

// IndexSummary adds a task summary to the user's memory (idempotent per task).
func (o *Orch) IndexSummary(ctx context.Context, userID string, t contracts.Task, summary string) {
	summary = clip(summary, MaxSummaryChars)
	if summary == "" {
		return
	}
	body := "task summary"
	if t.Title != "" {
		body += " (" + clip(t.Title, maxTaskTitle) + ")"
	}
	body += ": " + summary
	o.upsert(ctx, userID, chunkSumPrefix+t.ID, t.ThreadID, body)
}

func (o *Orch) upsert(ctx context.Context, userID, chunkID, threadID, body string) {
	emb := o.embed(ctx, body)
	if err := o.st.UpsertChunk(ctx, userID, chunkID, threadID, body, emb); err != nil {
		log.Printf("orch: index %s: %v", chunkID, err)
		return
	}
	// The embedding can take seconds; if the thread was deleted meanwhile its
	// chunk cleanup already ran, so undo the late insert.
	if threadID != "" {
		if _, err := o.st.GetThread(ctx, userID, threadID); errors.Is(err, contracts.ErrNotFound) {
			if derr := o.st.DeleteChunk(ctx, userID, chunkID); derr != nil {
				log.Printf("orch: drop chunk %s of deleted thread: %v", chunkID, derr)
			}
		}
	}
}

// IndexMessageAsync indexes a message in the background.
func (o *Orch) IndexMessageAsync(userID string, m contracts.Message) {
	o.async(func(ctx context.Context) { o.IndexMessage(ctx, userID, m) })
}

// MessageSaved implements linkhub.Handler.
func (o *Orch) MessageSaved(_ context.Context, userID string, m contracts.Message) {
	o.IndexMessageAsync(userID, m)
}

// TaskSummary implements linkhub.Handler: a node stored a summary for t.
func (o *Orch) TaskSummary(_ context.Context, userID string, t contracts.Task) {
	o.async(func(ctx context.Context) {
		o.IndexSummary(ctx, userID, t, t.Summary)
		if t.ParentTaskID != "" && contracts.TaskTerminal(t.Status) {
			o.deliverChildResult(t.UserID, t.ID)
		}
	})
}
