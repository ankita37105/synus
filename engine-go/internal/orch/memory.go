package orch

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch/botrun"
	"github.com/synus/hub/internal/wire"
)

// Memory sizing. The run context's memory section is capped at ~1.5K tokens,
// estimated at ~4 bytes per token (a safe over-estimate for multibyte text).
const (
	memoryBudgetTokens = 1500
	memoryBytesPerTok  = 4
	memoryBudgetBytes  = memoryBudgetTokens * memoryBytesPerTok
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
// (shared memories, then messages and task summaries of ANY server/thread,
// deduplicated and capped ~6 KB), the project
// and the user's servers. exclude lists chunk ids already present in the run's
// own message history.
func (o *Orch) BuildContext(ctx context.Context, userID, query, projectID string, exclude map[string]bool) wire.RunContext {
	return o.BuildContextFor(ctx, userID, "", query, projectID, exclude)
}

// BuildContextFor is BuildContext for a run of bot botID ("" = default bot).
// Shared memory recall is scoped to the bot: shared memories plus the bot's
// own (a bot with MemoryPolicy "private" gets only its own).
func (o *Orch) BuildContextFor(ctx context.Context, userID, botID, query, projectID string, exclude map[string]bool) wire.RunContext {
	scope := MemoryScope{BotID: botID}
	if b, ok := botrun.Resolve(ctx, o.st, userID, botID, ""); ok {
		scope.BotID = b.ID
		scope.OwnOnly = b.MemoryPolicy == contracts.MemoryPrivate
	}
	rc := wire.RunContext{Memory: o.mergedRecall(ctx, userID, scope, query, exclude), Servers: []wire.ServerRef{}}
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

// sharedMemoryK is how many shared memories (docs/autonomy-contract.md 7) a run gets.
const sharedMemoryK = 8

// MemoryHit is one result of the shared memory search (docs/autonomy-contract.md 7.1):
// the memory text plus its provenance. The hub wiring adapts the memory package's
// snippets to it.
type MemoryHit struct {
	ID        string // memory id ("" = unknown; used to mark it as recalled)
	Kind      string // fact|decision|result|file|preference|note
	Text      string
	Node      string    // name of the server that wrote it ("" = unknown / web)
	CreatedAt time.Time // zero = unknown
}

// MemoryScope scopes a recall to one bot's run: shared memories plus the bot's
// own; OwnOnly (bots with MemoryPolicy "private") drops the shared ones. The
// zero value is the unscoped view.
type MemoryScope struct {
	BotID   string
	OwnOnly bool
}

// MemorySearcher is the shared memory store: top-k memories of a user for a query.
type MemorySearcher interface {
	Search(ctx context.Context, userID, query string, k int, scope MemoryScope) ([]MemoryHit, error)
}

// SetMemorySearcher adds the shared memory to BuildContext (merged ahead of the
// message/summary recall); nil (default) keeps that recall only.
func (o *Orch) SetMemorySearcher(m MemorySearcher) { o.memSearch = m }

// mergedRecall is run.context.memory: the shared memories first (with
// provenance), then the message/task-summary recall, deduplicated by text and
// packed into one memoryBudgetBytes budget (at most memorySearchK snippets).
func (o *Orch) mergedRecall(ctx context.Context, userID string, scope MemoryScope, query string, exclude map[string]bool) []wire.MemorySnippet {
	out := []wire.MemorySnippet{}
	seen := map[string]bool{}
	var touched []string
	used := 0
	// add packs one snippet; false = the budget or the count is exhausted.
	add := func(sn wire.MemorySnippet, id string) bool {
		key := dedupeKey(sn.Text)
		if key == "" || seen[key] {
			return true
		}
		if used+snippetBytes(sn) > memoryBudgetBytes {
			// Keep what fits of the first overflowing snippet, then stop.
			if room := memoryBudgetBytes - used - len(sn.Source); room > 200 {
				sn.Text = cutBytes(sn.Text, room)
				used += snippetBytes(sn)
				out = append(out, sn)
				if id != "" {
					touched = append(touched, id)
				}
			}
			return false
		}
		seen[key] = true
		used += snippetBytes(sn)
		out = append(out, sn)
		if id != "" {
			touched = append(touched, id)
		}
		return len(out) < memorySearchK
	}
	defer func() { o.touchMemories(userID, touched) }()
	for _, r := range o.sharedRecall(ctx, userID, scope, query) {
		if !add(r.sn, r.id) {
			return out
		}
	}
	for _, sn := range o.recall(ctx, userID, query, exclude) {
		if !add(sn, "") {
			break
		}
	}
	return out
}

// snippetBytes is what a snippet costs in the memory budget.
func snippetBytes(sn wire.MemorySnippet) int { return len(sn.Source) + len(sn.Text) }

// recalled is one shared-memory snippet with the id of the memory behind it.
type recalled struct {
	sn wire.MemorySnippet
	id string
}

// touchMemories marks recalled memories as used (last_used_at) without ever
// blocking the run; stores without a consolidator skip it.
func (o *Orch) touchMemories(userID string, ids []string) {
	if len(ids) == 0 {
		return
	}
	mc, ok := o.st.(contracts.MemoryConsolidator)
	if !ok {
		return
	}
	ids = append([]string(nil), ids...)
	o.async(func(ctx context.Context) {
		if err := mc.TouchMemories(ctx, userID, ids, 0); err != nil {
			log.Printf("orch: touch memories: %v", err)
		}
	})
}

// dedupeKey normalizes snippet text for duplicate detection (case and
// whitespace insensitive).
func dedupeKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// sharedRecall returns the top shared memories for query with provenance in Source
// ("decision, server alpha, 2026-11-20"), or nil when there is no searcher, it fails
// or finds nothing (mergedRecall then has only the message/summary recall).
func (o *Orch) sharedRecall(ctx context.Context, userID string, scope MemoryScope, query string) []recalled {
	if o.memSearch == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	hits, err := o.memSearch.Search(ctx, userID, clip(query, queryMaxRunes), sharedMemoryK, scope)
	if err != nil {
		log.Printf("orch: shared memory search: %v", err)
		return nil
	}
	var out []recalled
	used := 0
	for _, h := range hits {
		text := clip(h.Text, snippetMaxRunes)
		if text == "" {
			continue
		}
		sn := wire.MemorySnippet{Source: memoryProvenance(h), Text: text}
		if used+snippetBytes(sn) > memoryBudgetBytes {
			break
		}
		used += snippetBytes(sn)
		out = append(out, recalled{sn: sn, id: h.ID})
		if len(out) == sharedMemoryK {
			break
		}
	}
	return out
}

// memoryProvenance renders "kind, server NAME, YYYY-MM-DD" (missing parts left out).
func memoryProvenance(h MemoryHit) string {
	parts := []string{}
	if k := strings.TrimSpace(h.Kind); k != "" {
		parts = append(parts, k)
	} else {
		parts = append(parts, "memory")
	}
	if n := strings.TrimSpace(h.Node); n != "" {
		parts = append(parts, "server "+clip(n, 40))
	}
	if !h.CreatedAt.IsZero() {
		parts = append(parts, h.CreatedAt.UTC().Format("2006-01-02"))
	}
	return strings.Join(parts, ", ")
}

// recall runs the hybrid memory search (vectors when an embedder works,
// full-text otherwise) and packs the hits into the byte budget.
func (o *Orch) recall(ctx context.Context, userID, query string, exclude map[string]bool) []wire.MemorySnippet {
	out := []wire.MemorySnippet{}
	q := keywordQuery(query)
	if q == "" {
		return out
	}
	emb := o.embedWithin(ctx, clip(query, queryMaxRunes), recallEmbedBudget)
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
		if used+len(src)+len(text) > memoryBudgetBytes {
			// Keep what fits of the first overflowing snippet, then stop.
			if room := memoryBudgetBytes - used - len(src); room > 200 {
				out = append(out, wire.MemorySnippet{Source: src, Text: cutBytes(text, room)})
			}
			break
		}
		used += len(src) + len(text)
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

// recallEmbedBudget caps the wait for the recall query's embedding in
// BuildContext: past it (a slow or saturated embedder) the recall is FTS only,
// so starting a run never waits on the model.
const recallEmbedBudget = 300 * time.Millisecond

// embedWithin is embed with a time budget: nil when the vector is not ready
// within d (an embedder that ignores ctx finishes in the background).
func (o *Orch) embedWithin(ctx context.Context, text string, d time.Duration) []float32 {
	if o.emb == nil || strings.TrimSpace(text) == "" {
		return nil
	}
	ectx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	ch := make(chan []float32, 1)
	go func() { ch <- o.embed(ectx, text) }()
	select {
	case v := <-ch:
		return v
	case <-ectx.Done():
		return nil
	}
}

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
