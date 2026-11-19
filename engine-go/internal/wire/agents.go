package wire

import (
	"encoding/json"
	"regexp"
)

// Agent panel (docs/agent-panel-contract.md, SYNUS-API "Agent panel: subagents
// of a task (v3.4)"): live subagents of one node task and their controls.
const (
	// CapAgents: the link can list and control a run's subagents (agent_control).
	CapAgents = "agents"
	// FrameAgentControl (hub -> node, acked): AgentControlData; ack body AgentControlReply.
	FrameAgentControl = "agent_control"

	KindAgentSpawned  = "agent_spawned"  // {task_id, agent: SubAgent}
	KindAgentUpdated  = "agent_updated"  // {task_id, agent_id, patch: Partial<SubAgent>}
	KindAgentStep     = "agent_step"     // {task_id, agent_id, step: AgentStep}
	KindAgentMessage  = "agent_message"  // {task_id, agent_id, line: AgentLogLine}
	KindAgentFinished = "agent_finished" // {task_id, agent_id, status, summary, ...}

	CodeAgentNotFound = "agent_not_found"
	CodeAgentFinished = "agent_finished"
	CodeAgentRunning  = "agent_running"
	CodeLimit         = "limit"
	CodeNotSupported  = "not_supported"
)

// Agent control actions (AgentControlData.Action).
const (
	AgentActList      = "list"
	AgentActSpawn     = "spawn"
	AgentActMessage   = "message"
	AgentActPause     = "pause"
	AgentActResume    = "resume"
	AgentActStop      = "stop"
	AgentActRetry     = "retry"
	AgentActPauseAll  = "pause_all"
	AgentActResumeAll = "resume_all"
	AgentActStopAll   = "stop_all"
)

// AgentIDPattern is the shape every agent id crossing an API must have.
var AgentIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// AgentControlData is the data of an agent_control frame (hub -> node), always acked.
type AgentControlData struct {
	TaskID  string `json:"task_id"`
	AgentID string `json:"agent_id,omitempty"` // "" for spawn, list and *_all
	// Action: list | spawn | message | pause | resume | stop | retry | pause_all | resume_all | stop_all
	Action  string `json:"action"`
	Text    string `json:"text,omitempty"`    // message
	Goal    string `json:"goal,omitempty"`    // spawn, retry
	Name    string `json:"name,omitempty"`    // spawn
	Role    string `json:"role,omitempty"`    // spawn
	Model   string `json:"model,omitempty"`   // spawn, retry
	Context string `json:"context,omitempty"` // spawn, retry
}

// AgentControlReply is the ack body beyond {ref_id, ok, error?, code?}.
type AgentControlReply struct {
	Agent     json.RawMessage   `json:"agent,omitempty"`  // spawn, retry: the new SubAgent
	Agents    []json.RawMessage `json:"agents,omitempty"` // list
	AllPaused bool              `json:"all_paused,omitempty"`
	Status    string            `json:"status,omitempty"` // message: queued | rejected
}
