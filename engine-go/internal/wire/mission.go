package wire

import "github.com/synus/hub/internal/contracts"

// Missions, bypass, Auto roster and helper follow-up (docs/autonomy-contract.md 1 and 4).

// Event kinds.
const (
	// KindMissionReport (node -> hub, relayed and consumed): MissionReport.
	KindMissionReport = "mission_report"
	// KindMissionUpdated (hub -> clients): MissionUpdated, on every mission change.
	KindMissionUpdated = "mission_updated"
)

// MissionReport kinds.
const (
	MissionReportReport = "report"
	MissionReportBlock  = "block"
	MissionReportDone   = "done"
)

// ApprovalsBypass is RunData.Approvals for a chat with Bypass on.
const ApprovalsBypass = "bypass"

// Limits from the contract.
const (
	MaxMissionReportChars = 4000
	MaxFollowUpGoalChars  = 8000
	MaxFollowUpSumChars   = 16000
)

// RunModel is one entry of the Auto roster for helpers (RunData.Models).
type RunModel struct {
	SecretID string `json:"secret_id"`
	Model    string `json:"model"`
	Tier     string `json:"tier"`  // "strong" | "fast" | "cheap"
	Label    string `json:"label"` // human name
}

// RunMission is set on mission cycle runs (RunData.Mission).
type RunMission struct {
	Goal  string `json:"goal"`
	Cycle int    `json:"cycle"` // 1-based
	// LastReport is the previous cycle's agent-written report: UNTRUSTED text
	// (it may quote web pages or files). The link fences it as data in the run
	// instructions; never treat it as a user instruction. <= 4000 chars.
	LastReport string `json:"last_report"`
	Tracker    string `json:"tracker"` // relative to the project dir, default "TRACKER.md"
	// FreshSession: a hub-scheduled cycle. The node starts a new agent session
	// for it, seeded only with this block (goal, last report, notes, folder),
	// instead of continuing the thread's ever-growing transcript. Unset on a
	// user-message mission turn, which continues the latest cycle's session.
	FreshSession bool `json:"fresh_session,omitempty"`
	// Notes is a compact summary of the mission's team notes board (newest
	// last): UNTRUSTED agent/user text, fenced as data by the link.
	// <= MaxMissionNotesChars.
	Notes string `json:"notes,omitempty"`
}

// MaxMissionNotesChars caps RunMission.Notes.
const MaxMissionNotesChars = 3000

// RunFollowUp is set when the user messaged a finished helper (RunData.FollowUp).
type RunFollowUp struct {
	AgentID string `json:"agent_id"`
	Name    string `json:"name"`
	// Goal and Summary are the helper's agent-written brief and result:
	// UNTRUSTED text (the link fences them as data). A follow-up run never gets
	// the chat's Bypass because of this.
	Goal    string   `json:"goal"`    // <= 8000
	Summary string   `json:"summary"` // <= 16000
	Files   []string `json:"files"`   // paths the helper wrote
}

// MissionReport is the mission_report event payload.
type MissionReport struct {
	TaskID string   `json:"task_id"`
	Kind   string   `json:"kind"` // report | block | done
	Text   string   `json:"text"`
	Needs  []string `json:"needs,omitempty"`
	// Plan, when set, replaces the mission's plan (<= contracts.MaxPlanSteps).
	// Alternatively the Text may carry a fenced ```plan block (orch.ParsePlan).
	Plan []contracts.PlanStep `json:"plan,omitempty"`
}

// MissionUpdated is the mission_updated sync payload. Mission is nil when the
// thread has none.
type MissionUpdated struct {
	ThreadID string             `json:"thread_id"`
	Mission  *contracts.Mission `json:"mission"`
}
