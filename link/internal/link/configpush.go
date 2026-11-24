package link

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/vault"
)

const agentNamePlaceholder = "{{AGENT_NAME}}"

var modeText = map[string]string{
	"auto":      "do this on your own, no need to ask",
	"when_told": "only do this when the user explicitly asks",
	"ask":       "ask the user and wait for approval before doing this",
	"hand_off":  "do not do this yourself; hand it back to the user",
}

func (h *Handler) handlePushConfig(f Frame) {
	var d PushConfigData
	if err := json.Unmarshal(f.Data, &d); err != nil {
		h.ack(f, errors.New("invalid push_config payload"), nil)
		return
	}
	if err := h.Store.ApplyConfig(h.base(), d); err != nil {
		h.Log.Warn("applying config failed", "error", err)
		h.ack(f, errors.New("could not apply the config on the node"), nil)
		return
	}
	if h.RulesFile != "" {
		if err := saveRules(h.RulesFile, d.Rules); err != nil {
			h.Log.Warn("caching rules failed", "error", err)
		}
	}
	h.Log.Info("config applied", "rules", len(d.Rules), "connectors", d.MCP != nil)
	h.ack(f, nil, nil)
	h.mcpChanged(d.MCP)
}

// cleanText strips control characters and bounds the length (in runes).
func cleanText(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

// cleanName strips control characters and bounds the length of names and labels.
func cleanName(s string) string { return cleanText(s, 64) }

// ApplyConfig writes synus-rules.md and re-renders SOUL.md from its template.
func ApplyConfig(home string, d PushConfigData) error {
	if d.FallbacksOnly {
		return applyFallbacks(home, d.Fallbacks)
	}
	if d.Fallbacks != nil {
		if err := applyFallbacks(home, d.Fallbacks); err != nil {
			return err
		}
	}
	if err := applyMCP(home, d.MCP); err != nil {
		return err
	}
	name := cleanName(d.AgentName)
	if err := fsutil.WriteFileAtomic(filepath.Join(home, "synus-rules.md"), []byte(renderRules(name, d.Rules)), 0o644); err != nil {
		return fmt.Errorf("write rules: %w", err)
	}
	perms, err := json.MarshalIndent(permissionsFile{Rules: toPermissionRules(d.Rules)}, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(home, "permissions.json"), perms, 0o644); err != nil {
		return fmt.Errorf("write permissions: %w", err)
	}
	if name == "" {
		return nil
	}
	return renderSoul(home, name)
}

type permissionsFile struct {
	Rules []Rule `json:"rules"`
}

// toPermissionRules maps contract modes to the agent guide's levels (ask -> ask_first).
func toPermissionRules(in []Rule) []Rule {
	out := make([]Rule, 0, len(in))
	for _, r := range in {
		if r.Mode == "ask" {
			r.Mode = "ask_first"
		}
		out = append(out, r)
	}
	return out
}

func saveRules(path string, rules []Rule) error {
	b, err := json.Marshal(permissionsFile{Rules: toPermissionRules(rules)})
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, b, 0o600)
}

// rulesNote is the short note prepended to each run so the rules always reach the agent.
// path is the rules cache in the link state dir (same format as permissions.json).
func rulesNote(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var p permissionsFile
	if json.Unmarshal(b, &p) != nil || len(p.Rules) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("[Synus permission rules from the user (levels: auto, when_told, ask_first, hand_off):")
	for _, r := range p.Rules {
		if a := strings.Join(strings.Fields(r.Action), " "); a != "" {
			fmt.Fprintf(&sb, " %s=%s;", a, r.Mode)
		}
	}
	sb.WriteString("]\n\n")
	return sb.String()
}

func renderRules(name string, rules []Rule) string {
	var b strings.Builder
	b.WriteString("# Synus rules\n\n")
	b.WriteString("These rules were set by your user in the Synus app. They override your own judgement.\n")
	if name != "" {
		fmt.Fprintf(&b, "\nYour name is %s.\n", name)
	}
	b.WriteString("\n## Permissions\n\n")
	if len(rules) == 0 {
		b.WriteString("No custom rules. Ask before anything destructive or costly.\n")
	}
	for _, r := range rules {
		action := strings.Join(strings.Fields(r.Action), " ")
		if action == "" {
			continue
		}
		how, ok := modeText[r.Mode]
		if !ok {
			how = "ask the user before doing this"
		}
		fmt.Fprintf(&b, "- %s: %s.\n", action, how)
	}
	return b.String()
}

// renderSoul fills {{AGENT_NAME}} in SOUL.md. The first time a placeholder is seen the
// original is kept as SOUL.template.md so later renames re-render from it.
func renderSoul(home, name string) error {
	soul := filepath.Join(home, "SOUL.md")
	tmplPath := filepath.Join(home, "SOUL.template.md")
	// The installer ships the template at overlay/SOUL.md.tmpl; prefer it.
	tmpl, err := os.ReadFile(filepath.Join(home, "overlay", "SOUL.md.tmpl"))
	if errors.Is(err, os.ErrNotExist) {
		tmpl, err = os.ReadFile(tmplPath)
	}
	if errors.Is(err, os.ErrNotExist) {
		cur, rerr := os.ReadFile(soul)
		if errors.Is(rerr, os.ErrNotExist) {
			return nil // nothing to personalise yet
		}
		if rerr != nil {
			return rerr
		}
		if !strings.Contains(string(cur), agentNamePlaceholder) {
			return nil
		}
		tmpl = cur
		if err := fsutil.WriteFileAtomic(tmplPath, tmpl, 0o644); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	out := strings.ReplaceAll(neutralSoul(string(tmpl)), agentNamePlaceholder, name)
	return fsutil.WriteFileAtomic(soul, []byte(out), 0o644)
}

// linkHasBots: this build announces CapBots, so one agent profile may speak as several named
// bots (the run instructions name the bot per run).
const linkHasBots = true

// soulBotsMarker is in a SOUL template that already handles per-run bot names (agent/overlay/SOUL.md).
const soulBotsMarker = "given at the start of the run"

// soulBotsNote is appended to an older template that binds one fixed name, so the bot named
// in a run's instructions wins over it.
const soulBotsNote = "\n\nBots. Your name and job for each conversation are given at the start of the run. If none is given, you are " + agentNamePlaceholder + ". Speak as the bot the run names; never claim to be another of the user's bots.\n"

// neutralSoul makes a SOUL template name-neutral for a bots-capable link (see soulBotsNote).
func neutralSoul(tmpl string) string {
	if !linkHasBots || strings.Contains(tmpl, soulBotsMarker) {
		return tmpl
	}
	return strings.TrimRight(tmpl, "\n") + soulBotsNote
}

// applyMCP writes (or, for nil, removes) the synus-connectors MCP server entry and its token.
func applyMCP(home string, m *MCPConfig) error {
	v := &vault.Vault{Home: home}
	if m == nil {
		if err := v.RemoveConnectors(); err != nil {
			return fmt.Errorf("remove connectors: %w", err)
		}
		return nil
	}
	return v.PutConnectors(m.URL, m.Token)
}

// mcpChanged restarts the agent (it reads config.yaml and .env at startup) when the
// connector endpoint or token differs from the last one applied by this process. The
// first push after a link start with connectors always restarts (tokens rotate per connect).
func (h *Handler) mcpChanged(m *MCPConfig) {
	var cur MCPConfig
	if m != nil {
		cur = *m
	}
	h.mu.Lock()
	// The first push after a link start with no connectors changes nothing the agent loaded.
	changed := cur != h.mcpLast || (!h.mcpApplied && m != nil)
	h.mcpApplied = true
	h.mcpLast = cur
	h.mu.Unlock()
	if changed {
		h.agentEnvChanged()
	}
}

// applyFallbacks writes the synus-managed part of the agent's fallback_providers chain.
func applyFallbacks(home string, fb []FallbackProvider) error {
	if err := (&vault.Vault{Home: home}).SetFallbackProviders(fb); err != nil {
		return fmt.Errorf("write fallback providers: %w", err)
	}
	return nil
}
