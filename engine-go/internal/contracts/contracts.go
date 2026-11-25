// Package contracts defines the shared types and interfaces that every
// synus-hub module implements and depends on. Modules depend on THIS package,
// never on each other's concrete packages, so they can be built and tested in
// parallel. The REST shapes are specified in docs/SYNUS-API.md.
package contracts

import (
	"context"
	"errors"
	"time"
)

// Sentinel errors every store implementation must return (wrapped is fine) so
// callers can use errors.Is without importing a concrete store package.
var (
	// ErrNotFound: the row does not exist (or belongs to another user).
	ErrNotFound = errors.New("store: not found")
	// ErrInvalidTransition: a task status change that the state machine forbids.
	ErrInvalidTransition = errors.New("store: invalid task status transition")
	// ErrConflict: the id (or a unique value) is already taken.
	ErrConflict = errors.New("store: conflict")
	// ErrTokenInvalid: a join token is unknown, expired or already used.
	ErrTokenInvalid = errors.New("store: join token invalid, expired or used")
	// ErrProjectBusy: a project change is refused because one of its tasks is running.
	ErrProjectBusy = errors.New("store: project has a running task")
)

// ---- Core domain types ----

type User struct {
	ID        string
	Email     string
	Name      string
	CreatedAt time.Time
}

// AgentProfile is the user's named agent identity (name + simple avatar).
type AgentProfile struct {
	Name   string
	Shape  string // "orb" | "square" | "blob" | "spark"
	Color  string // "#rrggbb"
	Exists bool   // false when the user never saved a profile
}

type Thread struct {
	ID        string
	UserID    string
	Title     string
	NodeID    string
	ProjectID string // "" = quick chat (no project)
	CreatedAt time.Time
	UpdatedAt time.Time
	// Bots (Phase 1). BotID "" = the user's default bot.
	BotID        string
	Kind         string // ThreadKind*; "" = topic
	Summary      string // rolling summary used as hand-over on a fresh session
	SessionEpoch int    // bumped to start a fresh agent session (DM rollover)
	LastPreview  string // one-line preview of the last message, for the sidebar
}

type Message struct {
	ID        string
	ThreadID  string
	Role      string // "user" | "assistant" | "system"
	Content   string
	TaskID    string // optional
	CreatedAt time.Time
	// ReadAt is when the running agent read this user message (a steer sent
	// mid-run); nil until then and for every other message.
	ReadAt *time.Time `json:"read_at,omitempty"`
	// Bots (Phase 1). AuthorKind "" is derived from Role.
	AuthorKind  string // AuthorUser | AuthorBot | AuthorSystem
	AuthorBotID string // the bot that wrote it (channels, bot-to-bot)
	// Meta is optional JSON for structured system lines, e.g.
	// {"type":"routine_created","routine_id":...} (see contracts/routines.go,
	// SystemMeta*) or Phase 3 timeline lines ({"line":"messaged",...}, see
	// SystemLine in botmsg.go). "" for ordinary messages. Stored as given (<= 4 KB).
	Meta string
}

// SyncEvent is the append-only unit replayed to clients by seq_id.
type SyncEvent struct {
	SeqID     int64
	ThreadID  string
	Kind      string // see docs/SYNUS-API.md "Live sync"
	Payload   []byte // JSON
	CreatedAt time.Time
}

type Chunk struct {
	ID       string
	ThreadID string
	Body     string
	Score    float64
}

// ---- Store (split by concern) ----

// UserStore persists accounts and agent profiles (control.db).
type UserStore interface {
	CreateUser(ctx context.Context, email, name, pwHash string) (User, error)
	UserByEmail(ctx context.Context, email string) (User, string, error) // user, pwHash
	UserByID(ctx context.Context, userID string) (User, error)
	GetAgentProfile(ctx context.Context, userID string) (AgentProfile, error)
	SaveAgentProfile(ctx context.Context, userID string, p AgentProfile) error
}

// EventStore is the per-user append-only sync log.
type EventStore interface {
	AppendEvent(ctx context.Context, userID string, e SyncEvent) (seqID int64, err error)
	EventsSince(ctx context.Context, userID string, sinceSeq int64) ([]SyncEvent, error)
}

// ThreadStore persists threads and their messages (per-user vault).
type ThreadStore interface {
	CreateThread(ctx context.Context, userID string, t Thread) (Thread, error)
	ListThreads(ctx context.Context, userID string) ([]Thread, error)
	// GetThread returns one thread; ErrNotFound if absent.
	GetThread(ctx context.Context, userID, threadID string) (Thread, error)
	// DeleteThread removes a thread with its messages, chunks and events. It
	// returns an error satisfying errors.Is(err, store.ErrNotFound) if absent.
	DeleteThread(ctx context.Context, userID, threadID string) error
	// ListMessages returns a thread's messages oldest-first; ErrNotFound if the
	// thread does not exist.
	ListMessages(ctx context.Context, userID, threadID string) ([]Message, error)
	SaveMessage(ctx context.Context, userID string, m Message) error
	// MarkMessagesRead stamps read_at on the user-role messages in ids that belong
	// to threadID AND taskID and are not read yet; any other id is ignored. It
	// returns the ids it newly marked.
	MarkMessagesRead(ctx context.Context, userID, threadID, taskID string, ids []string, at time.Time) ([]string, error)
	// SetThreadSession records a DM rollover: it sets the thread's SessionEpoch
	// and Summary (clipped to MaxThreadSummaryRunes). ErrNotFound if the thread
	// is absent or not the user's.
	SetThreadSession(ctx context.Context, userID, threadID string, epoch int, summary string) error
	// SetThreadPreview sets the thread's LastPreview (stored as PreviewLine).
	// SaveMessage already maintains it for user/assistant messages. ErrNotFound
	// if the thread is absent or not the user's.
	SetThreadPreview(ctx context.Context, userID, threadID, preview string) error
}

// RAGStore is hybrid (vector + keyword) memory over chunked content.
type RAGStore interface {
	UpsertChunk(ctx context.Context, userID, chunkID, threadID, body string, emb []float32) error
	HybridSearch(ctx context.Context, userID, query string, emb []float32, k int) ([]Chunk, error)
	// DeleteChunk removes one chunk (and its index rows); absent is not an error.
	DeleteChunk(ctx context.Context, userID, chunkID string) error
}

// Store is the full persistence boundary (control.db + per-user vault.db).
type Store interface {
	UserStore
	EventStore
	ThreadStore
	RAGStore
	NodeStore
	SecretStore
	TaskStore
	ScheduleStore
	RulesStore
	ProjectStore
	MissionStore
	Close() error
}

// ---- Embeddings ----

// Embedder produces 384-dim vectors locally (ONNX MiniLM int8).
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Dim() int
}

// ---- Sync hub ----

// Hub replays events since a client's last_seq_id then streams live deltas.
type Hub interface {
	// Publish fans a new event out to every connected client of userID.
	Publish(userID string, e SyncEvent)
}
