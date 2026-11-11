// Package link implements the websocket protocol between synus-link and the hub
// (docs/SYNUS-API.md, "Node daemon") and the handlers behind each frame type.
package link

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
)

// Frame is the envelope in both directions.
type Frame struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// NewID returns a random 128-bit hex id (UUID-shaped enough for correlation).
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Frame types, hub to node.
const (
	TypeRun          = "run"
	TypeStop         = "stop"
	TypeRespond      = "respond"
	TypePushSecret   = "push_secret"
	TypeDeleteSecret = "delete_secret"
	TypePushConfig   = "push_config"
	TypeUpdate       = "update"
	TypeUninstall    = "uninstall"
	TypePing         = "ping"
	// TypeScheduleSet pauses or resumes one agent cron job: {schedule_id, enabled}.
	TypeScheduleSet = "schedule_set"
	// TypeDelegateAck / TypeDelegateResult answer a node's delegate frame (v2.1).
	TypeDelegateAck    = "delegate_ack"
	TypeDelegateResult = "delegate_result"
)

// Frame types, node to hub.
const (
	TypeHello     = "hello"
	TypeAck       = "ack"
	TypeEvent     = "event"
	TypeSchedules = "schedules"
	TypeResources = "resources"
	TypePong      = "pong"
	// TypeDelegate hands a sub-task to another server through the hub (v2.1).
	TypeDelegate = "delegate"
)

// Event kinds (same as the browser sync stream).
const (
	KindDelta         = "delta"
	KindStep          = "step"
	KindSubagentDelta = "subagent_delta"
	KindApproval      = "approval_request"
	KindTaskUpdate    = "task_update"
	KindMessage       = "message"
	// KindTaskSummary carries the <= 2 KB summary the hub stores as memory.
	KindTaskSummary = "task_summary"
)

// ChatMessage is one entry of run.messages.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ModelSel is run.model.
type ModelSel struct {
	SecretID string `json:"secret_id"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url,omitempty"`
}

// RunData is the payload of a run frame.
type RunData struct {
	TaskID   string        `json:"task_id"`
	ThreadID string        `json:"thread_id"`
	Messages []ChatMessage `json:"messages"`
	Model    ModelSel      `json:"model"`
	Mode     string        `json:"mode"`
	// Context is the unified memory, project and server list the hub attaches (v2.1).
	Context *RunContext `json:"context,omitempty"`
}

// RunContext is run.context.
type RunContext struct {
	Memory  []MemorySnippet `json:"memory"`
	Project *ProjectRef     `json:"project"`
	Servers []ServerRef     `json:"servers"`
}

// MemorySnippet is one relevant memory excerpt.
type MemorySnippet struct {
	Source string `json:"source"`
	Text   string `json:"text"`
}

// ProjectRef names the project a run belongs to.
type ProjectRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// ServerRef is one of the user's servers.
type ServerRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// StopData is the payload of a stop frame.
type StopData struct {
	TaskID string `json:"task_id"`
}

// RespondData is the payload of a respond frame.
type RespondData struct {
	TaskID     string `json:"task_id"`
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"`
	Text       string `json:"text,omitempty"`
}

// PushSecretData is the payload of a push_secret frame.
type PushSecretData struct {
	SecretID string          `json:"secret_id"`
	Kind     string          `json:"kind"`
	Label    string          `json:"label"`
	Meta     json.RawMessage `json:"meta"`
	Sealed   string          `json:"sealed"`
}

// DeleteSecretData is the payload of a delete_secret frame.
type DeleteSecretData struct {
	SecretID string `json:"secret_id"`
}

// Rule is one permission rule.
type Rule struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Mode   string `json:"mode"`
}

// PushConfigData is the payload of a push_config frame.
type PushConfigData struct {
	Rules     []Rule `json:"rules"`
	AgentName string `json:"agent_name"`
}

// UpdateData is the payload of an update frame.
type UpdateData struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// ScheduleSetData is the payload of a schedule_set frame.
type ScheduleSetData struct {
	ScheduleID string `json:"schedule_id"`
	Enabled    bool   `json:"enabled"`
}
