// Package contracts defines the shared types and interfaces that every nx-hub
// module implements and depends on. Modules depend on THIS package, never on
// each other's concrete packages — so they can be built and tested in parallel.
package contracts

import (
	"context"
	"time"
)

// ---- Core domain types ----

type User struct {
	ID        string
	Email     string
	CreatedAt time.Time
}

type Thread struct {
	ID        string
	UserID    string
	Title     string
	CreatedAt time.Time
}

type Message struct {
	ID        string
	ThreadID  string
	Role      string // "user" | "assistant" | "system" | "subagent"
	Content   string
	CreatedAt time.Time
}

// SyncEvent is the append-only unit replayed to clients by seq_id.
type SyncEvent struct {
	SeqID     int64
	ThreadID  string
	Kind      string // "message" | "tool_call" | "subagent_delta" | "status"
	Payload   []byte // JSON
	CreatedAt time.Time
}

// ---- Store ----

// Store is the SQLite persistence boundary (control.db + per-user vault.db).
type Store interface {
	// control.db
	CreateUser(ctx context.Context, email, pwHash string) (User, error)
	UserByEmail(ctx context.Context, email string) (User, string, error) // user, pwHash
	CreditBalance(ctx context.Context, userID string) (microUSD int64, err error)
	Debit(ctx context.Context, userID string, microUSD int64) error
	// AddCredit increases a user's balance (top-ups, purchases, and refunds of
	// an unused pre-authorization hold). Creates the row if absent.
	AddCredit(ctx context.Context, userID string, microUSD int64) error
	RecordUsage(ctx context.Context, u Usage) error
	SaveKey(ctx context.Context, k APIKey) error
	ResolveKey(ctx context.Context, userID, provider string) (APIKey, error)
	// ListKeys returns the user's stored keys WITHOUT secret material.
	ListKeys(ctx context.Context, userID string) ([]APIKey, error)
	// DeleteKey removes one of the user's keys by id.
	DeleteKey(ctx context.Context, userID, keyID string) error

	// per-user vault.db
	AppendEvent(ctx context.Context, userID string, e SyncEvent) (seqID int64, err error)
	EventsSince(ctx context.Context, userID string, sinceSeq int64) ([]SyncEvent, error)
	SaveMessage(ctx context.Context, userID string, m Message) error

	// rag
	UpsertChunk(ctx context.Context, userID, chunkID, threadID, body string, emb []float32) error
	HybridSearch(ctx context.Context, userID, query string, emb []float32, k int) ([]Chunk, error)

	Close() error
}

type Usage struct {
	ID           string
	UserID       string
	Model        string
	InTok        int
	OutTok       int
	CostMicroUSD int64
	At           time.Time
}

type APIKey struct {
	ID        string
	UserID    string
	Kind      string // "byok" | "nexus"
	Provider  string // "openai" | "anthropic" | "openrouter" | ...
	EncSecret []byte
}

type Chunk struct {
	ID       string
	ThreadID string
	Body     string
	Score    float64
}

// ---- Embeddings ----

// Embedder produces 384-dim vectors locally (ONNX MiniLM int8).
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Dim() int
}

// ---- Gateway ----

// ChatRequest/Response mirror the OpenAI-compatible surface the gateway exposes.
type ChatRequest struct {
	Model    string
	Messages []Message
	Stream   bool
	UserID   string
	// MaxTokens caps the upstream completion length. Zero means "use the
	// gateway default"; the gateway always clamps to a sane maximum.
	MaxTokens int
}

// Gateway routes a chat request to the right upstream using a resolved key,
// streams deltas via onDelta, and returns token usage for metering.
type Gateway interface {
	Chat(ctx context.Context, req ChatRequest, onDelta func(text string)) (Usage, error)
}

// ---- Sub-agent DAG ----

type DAGNode struct {
	ID        string
	Goal      string
	Model     string
	DependsOn []string
}

type DAG struct {
	Nodes []DAGNode
}

// Supervisor plans a goal into a DAG and runs nodes as bounded goroutines,
// emitting progress as SyncEvents through emit.
type Supervisor interface {
	Plan(ctx context.Context, goal string) (DAG, error)
	Run(ctx context.Context, userID string, d DAG, emit func(SyncEvent)) error
}

// ---- Sync hub ----

// Hub replays events since a client's last_seq_id then streams live deltas.
type Hub interface {
	// Publish fans a new event out to every connected client of userID.
	Publish(userID string, e SyncEvent)
	// ServeWS upgrades an HTTP request to a sync websocket for userID.
	// (Implemented against http.ResponseWriter/*http.Request in the sync pkg.)
}

// ---- Payments ----

// Order statuses.
const (
	OrderPending = "pending"
	OrderPaid    = "paid"
	OrderFailed  = "failed"
	OrderExpired = "expired"
)

// PaymentOrder is a purchase of Nexus credit through a payment provider. The
// credit and price are fixed server-side when the order is created; a
// provider webhook only ever moves it to paid/failed/expired.
type PaymentOrder struct {
	ID                string
	UserID            string
	Provider          string // "razorpay" | "nowpayments"
	ProviderRef       string // provider's id for the hosted checkout (payment link / invoice)
	ProductID         string
	CreditMicroUSD    int64
	PriceMinor        int64  // amount the buyer pays, in minor units of Currency
	Currency          string // ISO code, upper-case
	Status            string
	ProviderPaymentID string
	CheckoutURL       string
	CreatedAt         time.Time
	PaidAt            time.Time // zero until paid
}

// OrderStore persists payment orders and settles them idempotently. It is a
// separate interface from Store so payment support stays optional.
type OrderStore interface {
	CreateOrder(ctx context.Context, o PaymentOrder) error
	OrderByID(ctx context.Context, orderID string) (PaymentOrder, error)
	OrderByProviderRef(ctx context.Context, provider, ref string) (PaymentOrder, error)
	ListOrders(ctx context.Context, userID string, limit int) ([]PaymentOrder, error)
	// SetOrderCheckout records the provider's checkout id/URL after the
	// hosted checkout was created.
	SetOrderCheckout(ctx context.Context, orderID, providerRef, checkoutURL string) error
	// CompleteOrder marks the order paid and credits the user in ONE
	// transaction. It is idempotent: if the order is already paid it returns
	// credited=false and no error, so duplicate webhooks never double-credit.
	CompleteOrder(ctx context.Context, orderID, providerPaymentID string) (credited bool, err error)
	// MarkOrder moves a still-pending order to failed/expired. No-op otherwise.
	MarkOrder(ctx context.Context, orderID, status string) error
}
