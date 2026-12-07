package link

// Autonomy contract v1 (docs/autonomy-contract.md sections 1 and 3): Bypass permissions, the Auto
// model roster for helpers, mission cycles (synus-mission report file -> mission_report event) and
// helper follow-ups.

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/vault"
)

const (
	// MissionsDirEnv overrides where synus-mission writes its report files (same variable as the CLI).
	MissionsDirEnv = "SYNUS_MISSIONS_DIR"

	maxMissionText     = 4000
	maxMissionNotes    = 3000
	maxMissionNeeds    = 20
	maxMissionNeed     = 200
	maxMissionFile     = 64 << 10
	maxMissionGoal     = 8000
	maxFollowUpGoal    = 8000
	maxFollowUpSummary = 16000
	maxFollowUpFiles   = 50
	maxRosterModels    = 8
	defaultTracker     = "TRACKER.md"
)

// bypassOn reports whether the run asks for Bypass permissions.
func bypassOn(d RunData) bool { return strings.TrimSpace(d.Approvals) == ApprovalsBypass }

// applyBypass sets the /v1/runs body fields approval_mode:"off", subagent_auto_approve:true and
// bypass_grant:<token>. The fields are only ever sent together with a grant token (the agent
// checks it against the grant file, bypassgrant.go); without one nothing is set and it reports
// false.
func applyBypass(rr *hermes.RunRequest, grant string) bool {
	if grant == "" {
		rr.ApprovalMode, rr.SubagentAutoApprove, rr.BypassGrant = "", false, ""
		return false
	}
	rr.ApprovalMode = "off"
	rr.SubagentAutoApprove = true
	rr.BypassGrant = grant
	return true
}

// ---- Auto roster ----

// rosterModel is one helper model the run instructions offer, with the provider name the agent
// knows it by (config.yaml providers: entry).
type rosterModel struct {
	Provider string
	Model    string
	Tier     string
	Label    string
}

var rosterModelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)

func cleanTier(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "strong", "fast", "cheap":
		return s
	}
	return ""
}

// rosterProviders makes each roster entry usable as a delegate_task provider and returns the
// usable ones. mainProvider is the provider the run itself uses (rr.Provider): the run's own key
// keeps that route (it may be the per-task scoped route). A sealed vault key is already a provider;
// a hub-stored key gets the hub proxy entry (ensureHubProvider). An entry that cannot be routed is
// left out (logged) and never fails the run.
func (h *Handler) rosterProviders(d RunData, mainProvider string) []rosterModel {
	var out []rosterModel
	seen := map[string]bool{}
	for _, m := range d.Models {
		if len(out) >= maxRosterModels {
			break
		}
		model := strings.TrimSpace(m.Model)
		if !envelope.ValidID(m.SecretID) || !rosterModelRe.MatchString(model) || seen[m.SecretID+"\x00"+model] {
			continue
		}
		seen[m.SecretID+"\x00"+model] = true
		provider := vault.ProviderRef(m.SecretID)
		switch {
		case m.SecretID == d.Model.SecretID && mainProvider != "":
			provider = mainProvider
		case h.usesHubProxy(m.SecretID):
			rd := RunData{TaskID: d.TaskID, ThreadID: d.ThreadID, Model: ModelSel{SecretID: m.SecretID, Model: model}}
			if err := h.ensureHubProvider(rd); err != nil {
				h.Log.Warn("helper model left out of the roster", "task_id", d.TaskID, "secret_id", m.SecretID, "error", err)
				continue
			}
		case h.Replay != nil && h.Replay.Kind(m.SecretID) != envelope.KindModel:
			continue // neither a sealed model key here nor a hub key this link can route
		}
		out = append(out, rosterModel{Provider: provider, Model: model, Tier: cleanTier(m.Tier), Label: cleanLine(m.Label, 60)})
	}
	return out
}

// ---- mission report file ----

// missionsDir is where synus-mission writes report files: $SYNUS_MISSIONS_DIR, else
// ~/.synus/missions of the agent user (the parent of the agent home), else of this user.
func missionsDir(agentHome string) string {
	if d := strings.TrimSpace(os.Getenv(MissionsDirEnv)); d != "" {
		return d
	}
	home := ""
	if agentHome != "" {
		home = filepath.Dir(filepath.Clean(agentHome))
	} else if u, err := os.UserHomeDir(); err == nil {
		home = u
	}
	return filepath.Join(home, ".synus", "missions")
}

var missionTaskRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// missionFile is the report file of a task ("" for an id that is not a safe file name).
func missionFile(dir, taskID string) string {
	if !missionTaskRe.MatchString(taskID) || strings.Trim(taskID, ".") == "" {
		return ""
	}
	return filepath.Join(dir, taskID+".json")
}

// clipRunes cuts s to at most max characters.
func clipRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

// parseMissionReport validates a report file's content. The task id always comes from the run.
func parseMissionReport(b []byte, taskID string) (MissionReport, error) {
	var raw struct {
		Kind  string `json:"kind"`
		Text  string `json:"text"`
		Needs []any  `json:"needs"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return MissionReport{}, errors.New("mission report is not valid JSON")
	}
	kind := strings.ToLower(strings.TrimSpace(raw.Kind))
	if kind != "report" && kind != "block" && kind != "done" {
		return MissionReport{}, errors.New("mission report has an unknown kind")
	}
	rep := MissionReport{TaskID: taskID, Kind: kind,
		Text: strings.TrimSpace(clipRunes(strings.TrimSpace(keepText(redact(raw.Text))), maxMissionText))}
	for _, n := range raw.Needs {
		s, ok := n.(string)
		if !ok {
			continue
		}
		if s = clipRunes(cleanLine(redact(s), 4*maxMissionNeed), maxMissionNeed); s != "" {
			rep.Needs = append(rep.Needs, s)
		}
		if len(rep.Needs) >= maxMissionNeeds {
			break
		}
	}
	return rep, nil
}

// newMissionReportKey is the report key a mission cycle is told to pass as --task: the task id
// plus a random per-run nonce. Task ids are easy to learn (inbox folders, file names), so another
// run on this server could otherwise write or replace this cycle's report; the nonce is only in
// this run's instructions. Falls back to the task id when the two do not fit a safe file name.
func newMissionReportKey(taskID string) string {
	key := taskID + "." + randHex(8)
	if missionFile("x", key) == "" {
		return taskID
	}
	return key
}

// takeMissionReport reads and removes the report file stored under key (the run's report key).
// The report is attributed to taskID. ok is false when there is none (or it is unreadable /
// invalid; an invalid file is still removed).
func takeMissionReport(dir, key, taskID string) (MissionReport, bool, error) {
	path := missionFile(dir, key)
	if path == "" {
		return MissionReport{}, false, nil
	}
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		if err == nil {
			return MissionReport{}, false, errors.New("mission report is not a regular file")
		}
		if errors.Is(err, os.ErrNotExist) {
			return MissionReport{}, false, nil
		}
		return MissionReport{}, false, err
	}
	// O_NOFOLLOW|O_NONBLOCK (unix) and a type check on the open descriptor: a symlink or FIFO
	// swapped in after the Lstat can neither redirect nor hang this read.
	f, err := os.OpenFile(path, os.O_RDONLY|openReadFlags, 0)
	if err != nil {
		return MissionReport{}, false, err
	}
	if ofi, err := f.Stat(); err != nil || !ofi.Mode().IsRegular() {
		f.Close()
		_ = os.Remove(path)
		return MissionReport{}, false, errors.New("mission report is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxMissionFile+1))
	f.Close()
	if err != nil {
		return MissionReport{}, false, err
	}
	rmErr := os.Remove(path)
	if len(b) > maxMissionFile {
		return MissionReport{}, false, errors.New("mission report is too large")
	}
	rep, err := parseMissionReport(b, taskID)
	if err != nil {
		return MissionReport{}, false, err
	}
	return rep, true, rmErr
}

// emitMissionReport sends the task's mission_report (if synus-mission wrote one) and deletes the
// file. Called at run end, before the final task_update, so the hub has it when the task finishes.
// Only mission cycles (which got a report key) read a report; a file under the bare task id was
// not written with this run's key, so it is removed unread.
func (h *Handler) emitMissionReport(t *taskState) {
	t.mu.Lock()
	key := t.reportKey
	t.mu.Unlock()
	if key == "" {
		return
	}
	dir := missionsDir(h.Home)
	if key != t.taskID {
		if p := missionFile(dir, t.taskID); p != "" {
			if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
				_ = os.Remove(p)
				h.Log.Warn("mission report without this run's key ignored", "task_id", t.taskID)
			}
		}
	}
	rep, ok, err := takeMissionReport(dir, key, t.taskID)
	if err != nil {
		h.Log.Warn("mission report", "task_id", t.taskID, "error", err)
	}
	if !ok {
		return
	}
	// A gateway may hand back an earlier tool result as the model's text; it is no report.
	t.mu.Lock()
	steps, commands := t.stepsDone, t.commands
	t.mu.Unlock()
	kind := rep.Kind
	if kind == "block" && t.bypass {
		kind = "report" // Bypass never pauses a mission (older hubs would block it); the needs stay as notes
	}
	p := map[string]any{"kind": kind, "text": scrubEchoText(rep.Text, steps, commands)}
	if len(rep.Needs) > 0 {
		p["needs"] = rep.Needs
	}
	h.sendOrQueue(TypeEvent, event(t, KindMissionReport, p))
}
