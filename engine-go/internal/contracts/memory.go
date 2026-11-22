package contracts

import "context"

// Shared memory (docs/autonomy-contract.md section 7.1): one user-scoped brain
// on the hub that every agent on every server reads and writes.
//
// MemoryStore is OPTIONAL: it is not embedded in Store, so existing fakes need
// no change. Callers type-assert:
//
//	ms, ok := st.(contracts.MemoryStore)
//
// Both the SQLite store and the Postgres store implement it.

// Memory kinds.
const (
	MemFact       = "fact"
	MemDecision   = "decision"
	MemResult     = "result"
	MemFile       = "file"
	MemPreference = "preference"
	MemNote       = "note"
)

// ValidMemoryKind reports whether k is one of the Mem* kinds.
func ValidMemoryKind(k string) bool {
	switch k {
	case MemFact, MemDecision, MemResult, MemFile, MemPreference, MemNote:
		return true
	}
	return false
}

// Memory sources: who wrote a memory. Trust orders them: a memory may only be
// superseded by one of equal or higher trust, so an agent can never retire
// what the user said.
const (
	MemSourceAgent         = "agent"          // an agent (POST /api/node/memory/add)
	MemSourceTaskSummary   = "task_summary"   // a node's task_summary event
	MemSourceMissionReport = "mission_report" // a mission cycle report
	MemSourceWeb           = "web"            // the user, from the panel
	MemSourceUser          = "user"           // the user (any other session-auth path)
)

// MemoryTrust ranks a source: 2 = the user, 1 = anything an agent produced.
func MemoryTrust(source string) int {
	switch source {
	case MemSourceWeb, MemSourceUser:
		return 2
	}
	return 1
}

// Note author kinds.
const (
	NoteAuthorAgent = "agent" // written by an agent on a node (author = "<node> · <agent>")
	NoteAuthorUser  = "user"  // written by the user from the panel (author = "you")
)

// Memory is one remembered item. Times are unix ms. A memory is "current"
// while ValidTo == 0; a contradicting newer fact supersedes it (ValidTo set,
// SupersededBy = the new id) instead of deleting it.
type Memory struct {
	ID        string `json:"id"`
	UserID    string `json:"-"`
	ProjectID string `json:"project_id,omitempty"`
	ThreadID  string `json:"thread_id,omitempty"`
	// Provenance: which server / agent / task / session wrote it.
	NodeID     string   `json:"node_id,omitempty"`
	AgentID    string   `json:"agent_id,omitempty"`
	TaskID     string   `json:"task_id,omitempty"`
	SessionID  string   `json:"session_id,omitempty"`
	Kind       string   `json:"kind"`
	Text       string   `json:"text"`
	Tags       []string `json:"tags"`       // never nil when read
	Importance int      `json:"importance"` // 1-5; 0 on write means 3
	Source     string   `json:"source,omitempty"`

	ValidFrom    int64  `json:"valid_from"`         // 0 on write means now
	ValidTo      int64  `json:"valid_to,omitempty"` // 0 = current
	SupersededBy string `json:"superseded_by,omitempty"`

	CreatedAt int64 `json:"created_at"`
	UpdatedAt int64 `json:"updated_at"`

	// Embedding is write-only on AddMemory (optional) and never returned by
	// reads; HasEmbedding/EmbedModel describe what is stored.
	Embedding    []float32 `json:"-"`
	EmbedModel   string    `json:"embed_model,omitempty"`
	HasEmbedding bool      `json:"-"`

	// Score is set by SearchMemories only (higher is better).
	Score float64 `json:"score,omitempty"`
}

// MemorySearch tunes SearchMemories. The zero value is a sensible default.
type MemorySearch struct {
	K             int      // results; <= 0 means 10, capped at 50
	ProjectID     string   // "" = all projects
	IncludeGlobal bool     // with ProjectID: also memories that have no project
	Kinds         []string // empty = every kind
	Since         int64    // unix ms; only memories updated at/after this
	// AsOf (unix ms) returns what was valid at that moment (including later
	// superseded memories). 0 = current memories only.
	AsOf int64
	// EmbedModel limits the vector half to rows embedded with this model
	// ("" = any row whose dimension matches the query embedding).
	EmbedModel string
	// Expand adds 1-hop graph expansion: memories that mention an entity whose
	// name/alias matches the query join the fusion as a third ranked list.
	Expand bool
}

// MemoryList filters ListMemories (newest updated first).
type MemoryList struct {
	ProjectID string   // "" = all projects (exact match otherwise)
	Kinds     []string // empty = every kind
	Before    int64    // unix ms cursor on updated_at (exclusive); 0 = from the newest
	Limit     int      // <= 0 means 50, capped at 500
	AllValid  bool     // true = include superseded memories
}

// MemEntity is a node of the user's knowledge graph. Unique per
// (user, type, normalised name).
type MemEntity struct {
	ID      string   `json:"id"`
	UserID  string   `json:"-"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Aliases []string `json:"aliases"` // never nil when read
	Summary string   `json:"summary"`
	// SummaryMemoryID is the memory the Summary was extracted from ("" =
	// unknown); deleting that memory clears the summary.
	SummaryMemoryID string `json:"summary_memory_id,omitempty"`
	UpdatedAt       int64  `json:"updated_at"`
}

// MemEdge is a temporal relation src -rel-> dst (entity ids). ValidTo == 0
// means it is still true.
type MemEdge struct {
	ID        string `json:"id"`
	UserID    string `json:"-"`
	Src       string `json:"src"`
	Dst       string `json:"dst"`
	Rel       string `json:"rel"`
	MemoryID  string `json:"memory_id,omitempty"`
	ValidFrom int64  `json:"valid_from"`
	ValidTo   int64  `json:"valid_to,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// Note is one line on a live team notes board (board = mission thread id or
// root task id).
type Note struct {
	ID      string `json:"id"`
	UserID  string `json:"-"`
	BoardID string `json:"board_id"`
	Author  string `json:"author"`
	// AuthorKind is NoteAuthorAgent or NoteAuthorUser ("" on old rows = agent).
	AuthorKind string `json:"author_kind"`
	Text       string `json:"text"`
	CreatedAt  int64  `json:"created_at"`
}

// MemoryStore is the shared-memory persistence boundary (optional; see top).
// Every method is owner scoped: another user's id behaves as ErrNotFound.
type MemoryStore interface {
	// AddMemory inserts m (UserID, Kind, Text required). Dedup: when the user
	// already has a CURRENT memory with the same normalised text (case,
	// whitespace and trailing punctuation ignored) — or, when m.Embedding is
	// given, one embedded with the same model at cosine >= 0.95 — no row is
	// inserted: the existing one gets updated_at = now and
	// importance = max(old, new), and (existingID, true) is returned.
	AddMemory(ctx context.Context, m Memory) (id string, duplicate bool, err error)
	// GetMemory returns one memory; ErrNotFound when absent or not the user's.
	GetMemory(ctx context.Context, userID, id string) (Memory, error)
	// SearchMemories fuses the FTS ranking and (when emb is given) the cosine
	// ranking with Reciprocal Rank Fusion (k=60), adds a small recency and
	// importance boost, and returns the top opts.K by Score. With an empty
	// query and no emb it returns the most recent memories. Current memories
	// only unless opts.AsOf is set.
	SearchMemories(ctx context.Context, userID, query string, emb []float32, opts MemorySearch) ([]Memory, error)
	ListMemories(ctx context.Context, userID string, q MemoryList) ([]Memory, error)
	// DeleteMemory hard-deletes one memory and everything derived from it: its
	// mentions, the edges extracted from it (memory_id = id), entity summaries
	// that came from it (cleared), and it un-does what it superseded: memories
	// with superseded_by = id become current again (valid_to = NULL) unless
	// their text is current again already, and the edges of those memories that
	// were closed by the supersession are reopened. ErrNotFound when absent /
	// not the user's.
	DeleteMemory(ctx context.Context, userID, id string) error
	// SupersedeMemory marks oldID as no longer current: valid_to = now and
	// superseded_by = newID (newID may be "" when it is simply retracted).
	// ErrConflict when newID's source is less trusted than oldID's
	// (MemoryTrust): an agent memory never supersedes a user one.
	SupersedeMemory(ctx context.Context, userID, oldID, newID string) error
	// SetMemoryEmbedding stores emb (and the model that made it). A nil/empty
	// emb marks the row "embedding skipped" for that model so it leaves the
	// MemoriesMissingEmbedding queue (e.g. the user has no key).
	SetMemoryEmbedding(ctx context.Context, id, model string, emb []float32) error
	// MemoriesMissingEmbedding lists current memories (oldest first) that have
	// no embedding, or — when model != "" — whose embedding was made by another
	// model (re-embed after a model change; skipped rows count as done only for
	// the model they were skipped for). userID "" = every user.
	MemoriesMissingEmbedding(ctx context.Context, userID, model string, limit int) ([]Memory, error)

	// UpsertEntity inserts or updates by (UserID, Type, normalised Name):
	// aliases are merged, a non-empty Summary replaces the old one (and its
	// SummaryMemoryID with it). Returns the stored entity.
	UpsertEntity(ctx context.Context, e MemEntity) (MemEntity, error)
	// SearchEntities matches name/aliases (case-insensitive substring); empty q
	// = most recently updated. limit <= 0 means 20.
	SearchEntities(ctx context.Context, userID, q string, limit int) ([]MemEntity, error)
	// AddEdge stores a relation between two of the user's entities
	// (ErrNotFound otherwise). An identical current edge (src, dst, rel) is
	// reused and its id returned.
	AddEdge(ctx context.Context, e MemEdge) (string, error)
	// InvalidateEdge sets valid_to (0 = now) on a current edge.
	InvalidateEdge(ctx context.Context, userID, edgeID string, at int64) error
	// Neighbours returns the edges touching entityID (current only unless
	// asOf > 0, then those valid at asOf) and the entities on their other ends.
	// limit <= 0 means 50.
	Neighbours(ctx context.Context, userID, entityID string, asOf int64, limit int) ([]MemEntity, []MemEdge, error)
	// LinkMention records that memoryID mentions entityID (idempotent).
	LinkMention(ctx context.Context, userID, memoryID, entityID string) error

	// AddNote appends to a board (UserID, BoardID, Text required).
	AddNote(ctx context.Context, n Note) (string, error)
	// DeleteNote removes one note of a board; ErrNotFound when absent / not the user's.
	DeleteNote(ctx context.Context, userID, boardID, id string) error
	// ListNotes returns the newest `limit` notes of a board in chronological
	// order. limit <= 0 means 100, capped at 1000.
	ListNotes(ctx context.Context, userID, boardID string, limit int) ([]Note, error)
}
