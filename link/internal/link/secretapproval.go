package link

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/delegate"
	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/vaultd"
)

// Vault exec approvals (PVAULT-NODE 3.3). `synus-secrets run --label X -- cmd` gets approval_required from
// synus-vaultd, then asks this link over the delegation socket (op secret_run). The link shows the exact
// command and the secret labels on an approval card (kind "command", once/session/always/deny), and only
// after the user approves it asks vaultd for a single-use token bound to those labels and that command's
// hash (vaultd approval_issue, link uid only) and hands the token back to the waiting CLI.
//
// session is remembered in memory until this process restarts; always is remembered on disk per
// (label set, binding digest). The binding digest (vaultd.InspectExec) covers the resolved absolute executable
// and the sha256 of its content, the cwd, the sha256 of argv and the hash of every regular-file argument (the
// script an interpreter runs), so rewriting deploy.sh or swapping the binary voids the approval. A command whose
// executable the agent uid can replace, or whose file arguments cannot be hashed, is only ever offered "once".
// A remembered approval skips the card and mints a fresh token each time.

const (
	secretPendingTTL = 15 * time.Minute // how long an unanswered card stays valid
	secretTokenTTL   = 5 * 60           // seconds; vaultd caps at 600
	secretMaxPending = 16
	// SecretMaxCommandChars is the longest command the card shows; anything longer is refused so a hostile
	// tail cannot hide past a truncated preview.
	SecretMaxCommandChars = 2048
)

var secretWires sync.Map // *Handler -> *secretWire

type secretWire struct {
	mu      sync.Mutex
	waiters map[string]*secretWaiter // approval id -> the blocked synus-secrets call
	session map[string]bool          // remembered for this link process
	always  map[string]bool          // remembered on disk
	loaded  bool
}

type secretWaiter struct {
	taskID    string
	rememberd bool        // session/always were offered on the card
	ch        chan string // buffered 1: once | session | always | deny
}

// secretAgentUID is the agent uid vaultd runs commands as (decides whether an executable is agent-writable).
// 0 when unknown, which makes every executable count as agent-writable (once only). Tests replace it.
var secretAgentUID = func() int {
	c, err := vaultd.LoadConfig(vaultd.ConfigPath())
	if err != nil {
		return 0
	}
	return c.AgentUID
}

func (h *Handler) secretWire() *secretWire {
	if v, ok := secretWires.Load(h); ok {
		return v.(*secretWire)
	}
	v, _ := secretWires.LoadOrStore(h, &secretWire{waiters: map[string]*secretWaiter{},
		session: map[string]bool{}, always: map[string]bool{}})
	return v.(*secretWire)
}

func (h *Handler) secretAlwaysPath() string {
	if h.RulesFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(h.RulesFile), "secret_approvals.json")
}

// secretKey identifies "these labels with this exact command, executable, cwd and scripts".
func secretKey(labels []string, argvSHA, bindDigest string) string {
	l := make([]string, len(labels))
	for i, s := range labels {
		l[i] = strings.ToLower(strings.TrimSpace(s))
	}
	sort.Strings(l)
	sum := sha256.Sum256([]byte(strings.Join(l, "\x00") + "\x01" + strings.ToLower(argvSHA) + "\x01" + bindDigest))
	return hex.EncodeToString(sum[:])
}

func (w *secretWire) loadAlways(path string) {
	if w.loaded {
		return
	}
	w.loaded = true
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var f struct {
		Keys []string `json:"keys"`
	}
	if json.Unmarshal(b, &f) == nil {
		for _, k := range f.Keys {
			w.always[k] = true
		}
	}
}

func (w *secretWire) saveAlways(path string) error {
	if path == "" {
		return nil
	}
	keys := make([]string, 0, len(w.always))
	for k := range w.always {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b, _ := json.Marshal(map[string]any{"v": 1, "keys": keys})
	return fsutil.WriteFileAtomic(path, b, 0o600)
}

// shellQuote renders argv the way a shell would need it, so the card shows the command exactly.
func shellQuote(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && !strings.ContainsAny(a, " \t\"'\\$`!*?[]{}()<>|&;#~") {
			out[i] = a
			continue
		}
		out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(out, " ")
}

// ApproveSecretRun implements delegate.SecretBroker for callers that cannot say where the command runs: refused,
// because an approval is bound to the working directory.
func (h *Handler) ApproveSecretRun(ctx context.Context, taskID string, labels []string, argvSHA string, argv []string) (delegate.SecretReply, error) {
	return h.ApproveSecretRunIn(ctx, taskID, labels, argvSHA, argv, "")
}

// ApproveSecretRunIn implements delegate.SecretBrokerCwd.
func (h *Handler) ApproveSecretRunIn(ctx context.Context, taskID string, labels []string, argvSHA string, argv []string, cwd string) (delegate.SecretReply, error) {
	if !vaultd.Installed() {
		return delegate.SecretReply{}, errors.New("this server has no Private Vault installed")
	}
	if vaultd.ArgvSHA256(argv) != strings.ToLower(argvSHA) {
		return delegate.SecretReply{}, errors.New("the command hash does not match the command")
	}
	for _, s := range append(append(append([]string{}, labels...), argv...), cwd) {
		if hasControl(s) || privDeceptive(s) {
			return delegate.SecretReply{}, errors.New("control or bidirectional-override characters in the command, the folder or a label")
		}
	}
	if cwd == "" || !filepath.IsAbs(cwd) {
		return delegate.SecretReply{}, errors.New("the working directory must be an absolute path")
	}
	shown := shellQuote(argv)
	if len([]rune(shown)) > SecretMaxCommandChars {
		return delegate.SecretReply{}, errors.New("the command is too long to show in full on an approval card; put it in a script file and run that")
	}
	bind, err := vaultd.InspectExec(argv, cwd, secretAgentUID())
	if err != nil {
		return delegate.SecretReply{}, errors.New("cannot approve this command: " + err.Error())
	}
	key := secretKey(labels, argvSHA, bind.Digest)
	canRemember := bind.Remembrable()
	w := h.secretWire()

	w.mu.Lock()
	w.loadAlways(h.secretAlwaysPath())
	remembered := canRemember && (w.always[key] || w.session[key])
	w.mu.Unlock()
	if remembered {
		h.Log.Info("vault exec approved by a remembered choice", "labels", len(labels))
		return h.secretIssue(ctx, labels, argvSHA, argv, bind), nil
	}

	taskID, err = h.resolveTask(taskID)
	if err != nil {
		return delegate.SecretReply{}, err
	}
	t := h.getTask(taskID)
	if t == nil {
		return delegate.SecretReply{}, errDelegateUnknown
	}
	w.mu.Lock()
	if len(w.waiters) >= secretMaxPending {
		w.mu.Unlock()
		return delegate.SecretReply{}, errors.New("too many secret approvals are waiting for an answer")
	}
	id := "s" + randHex(8)
	sw := &secretWaiter{taskID: taskID, rememberd: canRemember, ch: make(chan string, 1)}
	w.waiters[id] = sw
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.waiters, id)
		w.mu.Unlock()
	}()

	labelText := strings.Join(labels, ", ")
	choices := []string{ChoiceOnce, ChoiceDeny}
	note := ""
	if canRemember {
		choices = []string{ChoiceOnce, ChoiceSession, ChoiceAlways, ChoiceDeny}
	} else {
		note = " This one can only be allowed once: the program or a script it runs can be changed by the agent."
	}
	summary := "Run this command with your saved secret " + labelText + " in " + cwd + " (program " + bind.ExePath +
		"). The secret goes to this command only; the chat model never sees it, only the command's output." + note
	card := ApprovalRequest{
		ApprovalID: id,
		Summary:    summary,
		Command:    shown,
		Kind:       ApprovalKindCommand,
		Choices:    choices,
		Source:     "chat",
		ExpiresAt:  time.Now().Add(secretPendingTTL).Unix(),
	}
	h.sendOrQueue(TypeEvent, event(t, KindApproval, structMap(card)))
	h.send(TypeEvent, h.taskEvent(t, "waiting", ""))
	h.Log.Info("vault exec awaiting approval", "task_id", taskID, "approval_id", id, "labels", len(labels))

	timer := time.NewTimer(secretPendingTTL)
	defer timer.Stop()
	var choice string
	select {
	case choice = <-sw.ch:
	case <-timer.C:
		return delegate.SecretReply{Status: "error", Code: "expired", Msg: "the user did not answer in time"}, nil
	case <-ctx.Done():
		return delegate.SecretReply{}, ctx.Err()
	}
	if !canRemember && (choice == ChoiceSession || choice == ChoiceAlways) {
		choice = ChoiceOnce // never offered; a forged answer is only a once
	}
	switch choice {
	case ChoiceDeny:
		return delegate.SecretReply{Status: "denied", Code: "denied", Msg: "the user denied running this command with the secret"}, nil
	case ChoiceSession:
		w.mu.Lock()
		w.session[key] = true
		w.mu.Unlock()
	case ChoiceAlways:
		w.mu.Lock()
		w.always[key] = true
		serr := w.saveAlways(h.secretAlwaysPath())
		w.mu.Unlock()
		if serr != nil {
			h.Log.Warn("could not persist an always-allow choice", "error", serr)
		}
	}
	return h.secretIssue(ctx, labels, argvSHA, argv, bind), nil
}

// secretIssue asks vaultd for the single-use token bound to labels, the command, and what the user was shown
// (vaultd recomputes the binding itself and refuses if the executable or a script changed in between).
func (h *Handler) secretIssue(ctx context.Context, labels []string, argvSHA string, argv []string, shown *vaultd.ExecBind) delegate.SecretReply {
	ictx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out struct {
		Token string `json:"approval_token"`
	}
	err := h.pvClient().Do(ictx, "approval_issue",
		map[string]any{"labels": labels, "argv": argv, "cwd": shown.Cwd, "argv_sha256": strings.ToLower(argvSHA),
			"expect": shown, "ttl_s": secretTokenTTL}, &out)
	if err != nil || out.Token == "" {
		var ve *vaultd.Error
		if errors.As(err, &ve) {
			return delegate.SecretReply{Status: "error", Code: ve.Code, Msg: "the vault refused to issue the approval: " + ve.Msg}
		}
		return delegate.SecretReply{Status: "error", Code: "vaultd_unavailable", Msg: "the vault daemon is not reachable"}
	}
	return delegate.SecretReply{Status: "ok", Token: out.Token}
}

// handleSecretRespond answers a respond frame for a secret_run card; false when the approval id is not one.
func (h *Handler) handleSecretRespond(f Frame, d RespondData) bool {
	w := h.secretWire()
	w.mu.Lock()
	sw := w.waiters[d.ApprovalID]
	w.mu.Unlock()
	if sw == nil {
		return false
	}
	if sw.taskID != d.TaskID {
		h.ack(f, errors.New("unknown approval_id"), nil)
		return true
	}
	var choice string
	switch d.Decision {
	case DecisionApprove:
		choice = firstNonEmpty(d.Choice, ChoiceOnce)
		if !sw.rememberd && (choice == ChoiceSession || choice == ChoiceAlways) {
			choice = ChoiceOnce
		}
	case DecisionDeny:
		choice = ChoiceDeny
	default:
		h.ack(f, errors.New("decision must be approve or deny"), nil)
		return true
	}
	switch choice {
	case ChoiceOnce, ChoiceSession, ChoiceAlways, ChoiceDeny:
	default:
		h.ack(f, errors.New("unknown approval choice"), nil)
		return true
	}
	select {
	case sw.ch <- choice:
	default: // already answered
	}
	h.ack(f, nil, nil)
	return true
}
