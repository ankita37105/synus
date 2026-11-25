package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// Bot block lists -> the node's approvals.deny floor (Phase 4).
//
// One Hermes home serves every bot on a server, so a node's deny list is the
// union of the command-pattern block entries of every bot that may run there
// (bots pinned to the node and Auto bots, NodeID ""), merged with whatever the
// user put in approvals.deny themselves. Hermes refuses a matching command
// unconditionally, also under Bypass (tools/approval_floors.py).
//
// Ownership: the entries Synus added are recorded on the node under the
// bookkeeping key synus.bot_deny (wire.SynusBotDenyKey). On every sync the user's
// own entries are approvals.deny minus synus.bot_deny; Synus's new set is added
// to them and recorded again. So removing a block entry removes only Synus's copy,
// and an entry the user also wrote by hand is the user's (never removed by us).
//
// Only command patterns go to the node ("rm -rf *", "git push --force*"); tool or
// action names ("gmail_send", "send email") are enforced by the hub
// (connectortools.Decide) and the node's best-effort review hook instead.
//
// Older links do not know the keys and refuse the set (not_allowed): that is
// logged and ignored. A node without CapAgentConfig, or offline, is skipped; it
// gets the list on the next change (no push on reconnect yet).

const botDenyTimeout = 2 * time.Minute

// botDenyLocks serialises the syncs of one user (user id -> *sync.Mutex).
var botDenyLocks sync.Map

// pushBotDenyList recomputes the user's bot deny globs and pushes them to each
// online node of the user, in the background. Safe to call after any change of
// a bot's block list or server; never blocks the caller and never fails it.
func (s *server) pushBotDenyList(ctx context.Context, userID string) {
	if s.deps.Link == nil || userID == "" {
		return
	}
	if _, ok := s.deps.Store.(contracts.BotRuleStore); !ok {
		return
	}
	base := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("bot deny list: sync panicked: %v", r)
			}
		}()
		ctx, cancel := context.WithTimeout(base, botDenyTimeout)
		defer cancel()
		s.syncBotDenyList(ctx, userID)
	}()
}

// syncBotDenyList is the synchronous body of pushBotDenyList.
func (s *server) syncBotDenyList(ctx context.Context, userID string) {
	mu, _ := botDenyLocks.LoadOrStore(userID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()

	rs, ok := s.deps.Store.(contracts.BotRuleStore)
	if !ok || s.deps.Link == nil {
		return
	}
	bs, ok := s.deps.Store.(contracts.BotStore)
	if !ok {
		return
	}
	bots, err := bs.ListBots(ctx, userID, false)
	if err != nil {
		log.Printf("bot deny list: list bots: %v", err)
		return
	}
	var auto []string
	pinned := map[string][]string{}
	for _, b := range bots {
		if b.NodeID == "cloud" {
			continue // runs in the Synus cloud, not on a server
		}
		r, err := rs.GetBotRules(ctx, userID, b.ID)
		if err != nil {
			continue
		}
		globs := botDenyGlobs(r.Block)
		if b.NodeID == "" {
			auto = append(auto, globs...)
		} else {
			pinned[b.NodeID] = append(pinned[b.NodeID], globs...)
		}
	}
	nodes, err := s.deps.Store.ListNodes(ctx, userID)
	if err != nil {
		log.Printf("bot deny list: list nodes: %v", err)
		return
	}
	for _, n := range nodes {
		if !wire.HasCap(n.Caps, wire.CapAgentConfig) || !s.deps.Link.IsOnline(n.ID) {
			continue
		}
		ours := contracts.NormList(append(append([]string{}, auto...), pinned[n.ID]...))
		if err := s.syncNodeDeny(ctx, userID, n.ID, ours); err != nil {
			log.Printf("bot deny list: node %s: %v", clipLogID(n.ID), err)
		}
	}
}

// errDenyOldLink: the node's link does not know approvals.deny (ignored).
var errDenyOldLink = errors.New("the server's link does not support bot block lists yet (update the server)")

// syncNodeDeny merges ours into the node's approvals.deny (see the file comment)
// and writes it when something changed. Writing restarts the agent once its
// running tasks finish, so an unchanged list is never written.
func (s *server) syncNodeDeny(ctx context.Context, userID, nodeID string, ours []string) error {
	rep, err := s.deps.Link.AgentConfig(ctx, userID, nodeID, wire.AgentConfigData{Op: "get"})
	if err != nil {
		return denyRelayErr(err)
	}
	cur := denyListOf(rep.Values[wire.ApprovalsDenyKey])
	owned := denyListOf(rep.Values[wire.SynusBotDenyKey])
	newDeny, newOwned := mergeBotDeny(cur, owned, ours)
	if equalStrings(newDeny, cur) && equalStrings(newOwned, owned) {
		return nil // also: nothing to add on a node that never had a list (old links are not poked)
	}
	denyRaw, _ := json.Marshal(newDeny)
	ownedRaw, _ := json.Marshal(newOwned)
	_, err = s.deps.Link.AgentConfig(ctx, userID, nodeID, wire.AgentConfigData{Op: "set", Values: map[string]json.RawMessage{
		wire.ApprovalsDenyKey: denyRaw, wire.SynusBotDenyKey: ownedRaw,
	}})
	if err != nil {
		return denyRelayErr(err)
	}
	return nil
}

func denyRelayErr(err error) error {
	var ne *linkhub.NodeError
	if (errors.As(err, &ne) && ne.Code == wire.CodeNotAllowed) || errors.Is(err, linkhub.ErrNotSupported) ||
		errors.Is(err, linkhub.ErrNotImplemented) {
		return errDenyOldLink
	}
	return err
}

// mergeBotDeny returns the node's new approvals.deny and synus.bot_deny:
// the user's own entries (cur minus what Synus owned) in their order, then
// Synus's entries the user does not already have. Capped at wire.MaxDenyEntries
// (user entries first).
func mergeBotDeny(cur, owned, ours []string) (deny, newOwned []string) {
	ownedSet := map[string]bool{}
	for _, o := range owned {
		ownedSet[o] = true
	}
	userSet := map[string]bool{}
	deny = []string{}
	newOwned = []string{}
	for _, c := range cur {
		if !ownedSet[c] && !userSet[c] {
			userSet[c] = true
			deny = append(deny, c)
		}
	}
	for _, o := range ours {
		if userSet[o] || len(deny) >= wire.MaxDenyEntries {
			continue
		}
		userSet[o] = true // de-duplicate ours too
		deny = append(deny, o)
		newOwned = append(newOwned, o)
	}
	return deny, newOwned
}

func denyListOf(raw json.RawMessage) []string {
	var l []string
	if len(raw) == 0 || json.Unmarshal(raw, &l) != nil {
		return []string{}
	}
	out := make([]string, 0, len(l))
	for _, s := range l {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// shellCommands are first words that make a block entry a command pattern
// even without shell punctuation ("sudo reboot", "docker system prune").
var shellCommands = map[string]bool{
	"rm": true, "rmdir": true, "sudo": true, "su": true, "git": true, "docker": true, "kubectl": true, "helm": true,
	"curl": true, "wget": true, "chmod": true, "chown": true, "dd": true, "mkfs": true, "shutdown": true,
	"reboot": true, "poweroff": true, "halt": true, "systemctl": true, "service": true, "npm": true, "npx": true,
	"pnpm": true, "yarn": true, "pip": true, "pip3": true, "apt": true, "apt-get": true, "yum": true, "dnf": true,
	"kill": true, "pkill": true, "killall": true, "mv": true, "cp": true, "ssh": true, "scp": true, "rsync": true,
	"psql": true, "mysql": true, "terraform": true, "crontab": true, "iptables": true, "ufw": true, "find": true,
	"truncate": true, "shred": true, "sh": true, "bash": true, "python": true, "python3": true, "node": true,
	"gh": true, "aws": true, "gcloud": true, "az": true, "make": true, "redis-cli": true, "mongo": true,
}

// botDenyGlobs keeps the command-pattern entries of a block list, as
// approvals.deny globs (fnmatch, matched against each command of a shell line).
func botDenyGlobs(block []string) []string {
	var out []string
	for _, e := range block {
		if g, ok := denyGlob(e); ok {
			out = append(out, g)
		}
	}
	return out
}

// denyGlob reports whether a block entry is a command pattern and returns its
// glob. Single words ("gmail_send", "terminal", "github__*") are tool names;
// plain phrases ("send email", "delete files") are actions. A multi-word entry
// is a command when its first word is a known command or it carries shell
// punctuation or a glob ("rm -rf *", "git push --force*", "curl * | sh"). A
// pattern without a glob gets a trailing * so it also covers arguments.
func denyGlob(entry string) (string, bool) {
	e := strings.Join(strings.Fields(entry), " ")
	if e == "" || !strings.Contains(e, " ") || utf8.RuneCountInString(e) > wire.MaxDenyRunes-1 {
		return "", false
	}
	first := strings.ToLower(e[:strings.IndexByte(e, ' ')])
	if !shellCommands[first] && !strings.ContainsAny(e, "-/|>;&$=~*?[`") {
		return "", false
	}
	if !strings.ContainsAny(e, "*?[") {
		e += "*"
	}
	return e, true
}

func clipLogID(s string) string {
	if len(s) > 40 {
		return s[:40]
	}
	return s
}
