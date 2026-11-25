package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/synus/link/internal/envfile"
	"github.com/synus/link/internal/fsutil"
)

// AgentConfigKeys are the agent config keys the Synus panel may read and change (agent_config
// frame). The list mirrors engine-go wire.AgentConfigKeys; the link enforces it again so a bad
// hub cannot write anything else into config.yaml.
var AgentConfigKeys = []string{
	"approvals.mode", "approvals.timeout", "approvals.allow_always", "approvals.cron_mode",
	"disabled_toolsets", "platform_toolsets", "delegation.enabled", "delegation.max_concurrent_children",
	"web.backend", "mcp_servers", "platforms.telegram.enabled", "platforms.discord.enabled",
	// Phase 4: command globs refused unconditionally (also under Bypass), and the subset Synus
	// added from bot block lists (bookkeeping, so the hub removes only its own entries).
	"approvals.deny", "synus.bot_deny",
	// Phase 7: Slack on/off (the tokens are sealed platform_token secrets) and which bot answers on
	// each chat app (CapGatewayBots; the link renders the hub's value, see link/gatewaybots.go).
	"platforms.slack.enabled", "synus.gateway_bots",
}

// GatewayPlatformsEnv is the allowlist the agent's gateway reads (gateway/run.py
// SYNUS_GATEWAY_PLATFORMS): a platform only starts when it is named here.
const GatewayPlatformsEnv = "SYNUS_GATEWAY_PLATFORMS"

// connectorsServer is the MCP entry the hub manages (PutConnectors); the panel cannot touch it.
const connectorsServer = "synus-connectors"

// Errors for bad admin input. They are safe to show to the panel.
var (
	ErrConfigKey   = errors.New("that config key cannot be changed from the panel")
	ErrConfigValue = errors.New("invalid value for that config key")
)

type cfgKeyErr struct {
	key string
	err error
}

func (e *cfgKeyErr) Error() string { return e.err.Error() + ": " + e.key }
func (e *cfgKeyErr) Unwrap() error { return e.err }

var (
	nameRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,48}$`)
	toolsetRe  = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	backendRe  = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	platformRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

const maxMCPBytes = 64 << 10

// cfgSpec says where a key lives in config.yaml and how to check its value.
type cfgSpec struct {
	path     []string
	validate func(raw json.RawMessage) (any, error)
}

func boolV(raw json.RawMessage) (any, error) {
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, ErrConfigValue
	}
	return b, nil
}

func enumV(opts ...string) func(json.RawMessage) (any, error) {
	return func(raw json.RawMessage) (any, error) {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, ErrConfigValue
		}
		for _, o := range opts {
			if s == o {
				return s, nil
			}
		}
		return nil, ErrConfigValue
	}
}

func intV(min, max int) func(json.RawMessage) (any, error) {
	return func(raw json.RawMessage) (any, error) {
		var n int
		if err := json.Unmarshal(raw, &n); err != nil || n < min || n > max {
			return nil, ErrConfigValue
		}
		return n, nil
	}
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func stringListV(raw json.RawMessage) (any, error) {
	if isNull(raw) {
		return []string{}, nil
	}
	var l []string
	if err := json.Unmarshal(raw, &l); err != nil || len(l) > 64 {
		return nil, ErrConfigValue
	}
	for _, s := range l {
		if !toolsetRe.MatchString(s) {
			return nil, ErrConfigValue
		}
	}
	if l == nil {
		l = []string{}
	}
	return l, nil
}

func platformToolsetsV(raw json.RawMessage) (any, error) {
	if isNull(raw) {
		return map[string][]string{}, nil
	}
	var m map[string][]string
	if err := json.Unmarshal(raw, &m); err != nil || len(m) > 32 {
		return nil, ErrConfigValue
	}
	for p, l := range m {
		if !platformRe.MatchString(p) || len(l) > 64 {
			return nil, ErrConfigValue
		}
		for _, s := range l {
			if !toolsetRe.MatchString(s) {
				return nil, ErrConfigValue
			}
		}
		// The api_server base set must stay first, or runs from the app lose every tool.
		if p == "api_server" && (len(l) == 0 || l[0] != "hermes-api-server") {
			rest := make([]string, 0, len(l)+1)
			for _, s := range l {
				if s != "hermes-api-server" {
					rest = append(rest, s)
				}
			}
			m[p] = append([]string{"hermes-api-server"}, rest...)
		}
	}
	return m, nil
}

func mcpServersV(raw json.RawMessage) (any, error) {
	if len(raw) > maxMCPBytes {
		return nil, ErrConfigValue
	}
	if isNull(raw) {
		return map[string]any{}, nil
	}
	var m map[string]map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || len(m) > 64 {
		return nil, ErrConfigValue
	}
	out := map[string]any{}
	for name, entry := range m {
		if name == connectorsServer {
			continue // hub-managed
		}
		if !nameRe.MatchString(name) || entry == nil {
			return nil, ErrConfigValue
		}
		if err := checkMCPEntry(entry); err != nil {
			return nil, err
		}
		out[name] = entry
	}
	return out, nil
}

// ErrMCPStdio rejects MCP servers that would start a local process. The panel may only define
// remote (URL) servers; a local stdio server runs as the agent user, so it can only be added by
// the agent itself in chat, where approvals apply.
var ErrMCPStdio = errors.New("the panel can only add remote MCP servers (a url with optional headers); local command/stdio servers must be added by the agent in chat, where you approve them")

// Redacted is what AgentConfigGet shows in place of header and env values.
const Redacted = "••••"

// mcpAllowedFields are the entry fields the panel may set. Anything else (command, args, env,
// cwd, ...) is refused.
var mcpAllowedFields = map[string]bool{
	"url": true, "headers": true, "transport": true, "type": true,
	"enabled": true, "timeout": true, "connect_timeout": true,
}

func checkMCPEntry(entry map[string]any) error {
	for k := range entry {
		if !mcpAllowedFields[k] {
			if k == "command" || k == "args" || k == "env" || k == "cwd" {
				return ErrMCPStdio
			}
			return ErrConfigValue
		}
	}
	for _, k := range []string{"transport", "type"} {
		if t, ok := entry[k]; ok {
			s, _ := t.(string)
			switch strings.ToLower(s) {
			case "http", "https", "sse", "streamable-http", "streamable_http":
			case "stdio":
				return ErrMCPStdio
			default:
				return ErrConfigValue
			}
		}
	}
	u, _ := entry["url"].(string)
	pu, err := url.Parse(u)
	if u == "" || err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return ErrMCPStdio
	}
	if h, ok := entry["headers"]; ok && h != nil {
		hm, ok := h.(map[string]any)
		if !ok {
			return ErrConfigValue
		}
		for _, v := range hm {
			if _, ok := v.(string); !ok {
				return ErrConfigValue
			}
		}
	}
	return nil
}

// redactMCP replaces header and env values with Redacted (keys stay visible).
func redactMCP(servers map[string]any) {
	for _, e := range servers {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		for _, f := range []string{"headers", "env"} {
			if m, ok := em[f].(map[string]any); ok {
				for k := range m {
					m[k] = Redacted
				}
			}
		}
	}
}

// restoreRedacted puts the stored header value back where the panel echoed Redacted; a
// placeholder with no stored value is dropped.
func restoreRedacted(newServers map[string]any, old map[string]any) {
	for name, e := range newServers {
		em, _ := e.(map[string]any)
		hm, _ := em["headers"].(map[string]any)
		if hm == nil {
			continue
		}
		var oldH map[string]any
		if oe, ok := old[name].(map[string]any); ok {
			oldH, _ = oe["headers"].(map[string]any)
		}
		for k, v := range hm {
			if s, _ := v.(string); s == Redacted {
				if ov, ok := oldH[k]; ok {
					hm[k] = ov
				} else {
					delete(hm, k)
				}
			}
		}
	}
}

func webBackendV(raw json.RawMessage) (any, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil || !backendRe.MatchString(s) {
		return nil, ErrConfigValue
	}
	return s, nil
}

var cfgSpecs = map[string]cfgSpec{
	"approvals.mode":         {[]string{"approvals", "mode"}, enumV("smart", "manual", "off")},
	"approvals.timeout":      {[]string{"approvals", "timeout"}, intV(0, 86400)},
	"approvals.allow_always": {[]string{"approvals", "allow_always"}, boolV},
	"approvals.cron_mode":    {[]string{"approvals", "cron_mode"}, enumV("queue_to_chat", "deny")},
	"disabled_toolsets":      {[]string{"agent", "disabled_toolsets"}, stringListV},
	"platform_toolsets":      {[]string{"platform_toolsets"}, platformToolsetsV},
	"delegation.enabled":     {[]string{"delegation", "enabled"}, boolV},
	// Helpers a task may run at once (contract: autonomy v1 section 3).
	"delegation.max_concurrent_children": {[]string{"delegation", "max_concurrent_children"}, intV(1, 32)},
	"web.backend":                        {[]string{"web", "backend"}, webBackendV},
	"mcp_servers":                        {[]string{"mcp_servers"}, mcpServersV},
	"approvals.deny":                     {[]string{"approvals", "deny"}, denyListV},
	"synus.bot_deny":                     {[]string{"synus", "bot_deny"}, denyListV},
	"synus.gateway_bots":                 {[]string{"synus", "gateway_bots"}, gatewayBotsV},
}

// gatewayBotsV checks the stored form of synus.gateway_bots (link/gatewaybots.go renders it):
// {telegram|discord|slack: {bot_id, name, prompt}}, all strings, bounded.
func gatewayBotsV(raw json.RawMessage) (any, error) {
	if isNull(raw) {
		return map[string]any{}, nil
	}
	var m map[string]map[string]string
	if err := json.Unmarshal(raw, &m); err != nil || len(m) > 8 {
		return nil, ErrConfigValue
	}
	out := map[string]any{}
	for p, e := range m {
		if p != "telegram" && p != "discord" && p != "slack" {
			return nil, ErrConfigValue
		}
		id, name, prompt := e["bot_id"], e["name"], e["prompt"]
		if id == "" || len(id) > 128 || len(name) > 400 || prompt == "" || len(prompt) > 64<<10 || len(e) != 3 {
			return nil, ErrConfigValue
		}
		out[p] = map[string]any{"bot_id": id, "name": name, "prompt": prompt}
	}
	return out, nil
}

// Bounds of approvals.deny (mirror engine-go wire.MaxDenyEntries / MaxDenyRunes).
const (
	maxDenyEntries = 200
	maxDenyRunes   = 256
)

// denyListV: a list (or null) of non-empty single-line fnmatch globs ("rm -rf *").
func denyListV(raw json.RawMessage) (any, error) {
	if isNull(raw) {
		return []string{}, nil
	}
	var l []string
	if err := json.Unmarshal(raw, &l); err != nil || len(l) > maxDenyEntries {
		return nil, ErrConfigValue
	}
	for _, s := range l {
		if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > maxDenyRunes ||
			strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return nil, ErrConfigValue
		}
	}
	if l == nil {
		l = []string{}
	}
	return l, nil
}

// gatewayPlatformKeys maps the platforms.<p>.enabled keys to the gateway platform name.
var gatewayPlatformKeys = map[string]string{
	"platforms.telegram.enabled": "telegram",
	"platforms.discord.enabled":  "discord",
	"platforms.slack.enabled":    "slack",
}

// AgentConfigAllowed reports whether k may be read or set.
func AgentConfigAllowed(k string) bool {
	for _, x := range AgentConfigKeys {
		if x == k {
			return true
		}
	}
	return false
}

func nodeAt(root *yaml.Node, path []string) *yaml.Node {
	n := root
	for _, p := range path {
		if n == nil || n.Kind != yaml.MappingNode {
			return nil
		}
		n = mapGet(n, p)
	}
	return n
}

func setAt(root *yaml.Node, path []string, val *yaml.Node) {
	n := root
	for _, p := range path[:len(path)-1] {
		next := mapGet(n, p)
		if next == nil || next.Kind != yaml.MappingNode {
			next = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			mapSet(n, p, next)
		}
		n = next
	}
	mapSet(n, path[len(path)-1], val)
}

func removeAt(root *yaml.Node, path []string) {
	parent := root
	if len(path) > 1 {
		parent = nodeAt(root, path[:len(path)-1])
	}
	if parent != nil && parent.Kind == yaml.MappingNode {
		mapDelete(parent, path[len(path)-1])
	}
}

func toNode(v any) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, err
	}
	return &n, nil
}

// AgentConfigGet returns the current value of every allowlisted key that is set.
func (v *Vault) AgentConfigGet() (map[string]json.RawMessage, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := map[string]json.RawMessage{}
	data, err := os.ReadFile(v.ConfigFile())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var doc yaml.Node
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return nil, errors.New("config.yaml is not valid YAML")
		}
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 && doc.Content[0].Kind == yaml.MappingNode {
		root := doc.Content[0]
		for key, spec := range cfgSpecs {
			n := nodeAt(root, spec.path)
			if n == nil {
				continue
			}
			var val any
			if err := n.Decode(&val); err != nil {
				continue
			}
			if key == "mcp_servers" {
				if mm, ok := val.(map[string]any); ok {
					delete(mm, connectorsServer)
					redactMCP(mm)
				}
			}
			b, err := json.Marshal(val)
			if err != nil {
				continue // not representable as JSON (non-string map keys)
			}
			out[key] = b
		}
	}
	vars, _ := envfile.Parse(v.EnvFile())
	enabled := splitList(vars[GatewayPlatformsEnv])
	for key, p := range gatewayPlatformKeys {
		out[key], _ = json.Marshal(contains(enabled, p))
	}
	return out, nil
}

type cfgChange struct {
	spec cfgSpec
	val  any
}

// validateValues checks every key and value without writing anything.
func validateValues(values map[string]json.RawMessage) (map[string]cfgChange, map[string]bool, error) {
	changes := map[string]cfgChange{}
	gateway := map[string]bool{}
	for key, raw := range values {
		if p, ok := gatewayPlatformKeys[key]; ok {
			b, err := boolV(raw)
			if err != nil {
				return nil, nil, &cfgKeyErr{key, err}
			}
			gateway[p] = b.(bool)
			continue
		}
		spec, ok := cfgSpecs[key]
		if !ok {
			return nil, nil, &cfgKeyErr{key, ErrConfigKey}
		}
		val, err := spec.validate(raw)
		if err != nil {
			return nil, nil, &cfgKeyErr{key, err}
		}
		changes[key] = cfgChange{spec, val}
	}
	return changes, gateway, nil
}

// ValidateAgentConfig reports whether Set would accept values (no side effects).
func ValidateAgentConfig(values map[string]json.RawMessage) error {
	_, _, err := validateValues(values)
	return err
}

// AgentConfigSet validates every value first, then writes them all (one config.yaml
// rewrite). It returns the keys it applied, sorted.
func (v *Vault) AgentConfigSet(values map[string]json.RawMessage) ([]string, error) {
	changes, gateway, verr := validateValues(values)
	if verr != nil {
		return nil, verr
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(changes) > 0 {
		err := editYAML(v.ConfigFile(), func(root *yaml.Node) error {
			for key, c := range changes {
				val := c.val
				if key == "mcp_servers" {
					merged := map[string]any{}
					newServers := val.(map[string]any)
					if cur := nodeAt(root, c.spec.path); cur != nil && cur.Kind == yaml.MappingNode {
						if old := mapGet(cur, connectorsServer); old != nil {
							var o any
							if old.Decode(&o) == nil {
								merged[connectorsServer] = o
							}
						}
						var oldAll map[string]any
						if cur.Decode(&oldAll) == nil {
							restoreRedacted(newServers, oldAll)
						}
					} else {
						restoreRedacted(newServers, nil)
					}
					for k, e := range newServers {
						merged[k] = e
					}
					if len(merged) == 0 {
						removeAt(root, c.spec.path)
						continue
					}
					val = merged
				}
				n, err := toNode(val)
				if err != nil {
					return ErrConfigValue
				}
				setAt(root, c.spec.path, n)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("update config.yaml: %w", err)
		}
	}
	if len(gateway) > 0 {
		vars, _ := envfile.Parse(v.EnvFile())
		list := splitList(vars[GatewayPlatformsEnv])
		for p, on := range gateway {
			list = setMember(list, p, on)
		}
		if err := setGatewayEnv(v.EnvFile(), list); err != nil {
			return nil, fmt.Errorf("update env file: %w", err)
		}
	}
	applied := make([]string, 0, len(values))
	for k := range values {
		applied = append(applied, k)
	}
	sort.Strings(applied)
	return applied, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		out = append(out, strings.ToLower(p))
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func setMember(l []string, s string, on bool) []string {
	out := make([]string, 0, len(l)+1)
	for _, x := range l {
		if x != s {
			out = append(out, x)
		}
	}
	if on {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Marker prefixes of the managed block (internal/envfile); lines inside it are not edited in place.
const (
	blockBegin = "# >>> synus-link managed block"
	blockEnd   = "# <<< synus-link managed block"
)

// setGatewayEnv writes SYNUS_GATEWAY_PLATFORMS. install_overlay.sh seeds it as a plain line
// outside the managed block; that line is edited in place, so there is never a second,
// conflicting definition. When no plain line exists the variable goes into the managed block
// (and an empty list removes it).
func setGatewayEnv(path string, platforms []string) error {
	val := strings.Join(platforms, ",")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := strings.Split(string(data), "\n")
	in, found := false, false
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(t, blockBegin):
			in = true
		case strings.HasPrefix(t, blockEnd):
			in = false
		case !in && (strings.HasPrefix(t, GatewayPlatformsEnv+"=") || strings.HasPrefix(t, "export "+GatewayPlatformsEnv+"=")):
			lines[i] = GatewayPlatformsEnv + "=" + val
			found = true
		}
	}
	if found {
		return fsutil.WriteFileAtomic(path, []byte(strings.Join(lines, "\n")), 0o600)
	}
	return envfile.UpdateManaged(path, func(vars map[string]string) error {
		if val == "" {
			delete(vars, GatewayPlatformsEnv)
		} else {
			vars[GatewayPlatformsEnv] = val
		}
		return nil
	})
}

// ---- platform tokens (sealed platform_token secrets) ----

// PlatformOf maps a platform token variable to the gateway platform it belongs to ("" = not allowed).
func PlatformOf(env string) string {
	switch env {
	case "TELEGRAM_BOT_TOKEN":
		return "telegram"
	case "DISCORD_BOT_TOKEN":
		return "discord"
	case "SLACK_BOT_TOKEN", "SLACK_APP_TOKEN":
		return "slack"
	}
	return ""
}

func (v *Vault) platformTokensFile() string {
	return filepath.Join(v.SecretsDir(), "platform_tokens.json")
}

func (v *Vault) readPlatformTokens() (map[string]string, error) {
	data, err := os.ReadFile(v.platformTokensFile())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, errors.New("secrets/platform_tokens.json is corrupt")
	}
	return m, nil
}

func (v *Vault) writePlatformTokens(m map[string]string) error {
	if len(m) == 0 {
		if err := os.Remove(v.platformTokensFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(v.SecretsDir(), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(m)
	return fsutil.WriteFileAtomic(v.platformTokensFile(), b, 0o600)
}

// PutPlatformToken stores a gateway bot token in the managed .env block under env (which
// must be an allowlisted name) and records which secret id owns it. The platform stays
// off until it is enabled (platforms.<p>.enabled).
func (v *Vault) PutPlatformToken(id, env, token string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if PlatformOf(env) == "" {
		return ErrConfigKey
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return CodeAPIKeyEmpty
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	reg, err := v.readPlatformTokens()
	if err != nil {
		return err
	}
	// A new secret for the same variable replaces the old one.
	for oid, e := range reg {
		if e == env && oid != id {
			delete(reg, oid)
		}
	}
	if err := envfile.UpdateManaged(v.EnvFile(), func(vars map[string]string) error {
		vars[env] = token
		return nil
	}); err != nil {
		return fmt.Errorf("write env file: %w", err)
	}
	reg[id] = env
	return v.writePlatformTokens(reg)
}

// deletePlatformToken removes the token a secret id owns. Callers hold v.mu.
func (v *Vault) deletePlatformToken(id string) error {
	reg, err := v.readPlatformTokens()
	if err != nil {
		return err
	}
	env, ok := reg[id]
	if !ok {
		return nil
	}
	delete(reg, id)
	still := false
	for _, e := range reg {
		still = still || e == env
	}
	if !still {
		if err := envfile.UpdateManaged(v.EnvFile(), func(vars map[string]string) error {
			delete(vars, env)
			return nil
		}); err != nil {
			return fmt.Errorf("update env file: %w", err)
		}
	}
	return v.writePlatformTokens(reg)
}

// ManagedProviderPrefix marks the fallback_providers entries Synus owns: the
// provider ref of a synus-managed model secret ("custom:synus-<hex id>").
const ManagedProviderPrefix = "custom:synus-"

// FallbackProvider is one entry of the agent's fallback_providers chain.
type FallbackProvider struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// SetFallbackProviders makes the synus-managed part of config.yaml's
// fallback_providers (Hermes tries these in order when the primary fails) equal
// to entries. Entries the user added by hand (any other provider) stay first and
// untouched; the key is removed when nothing is left. Entries that are not a
// synus-managed provider ref, or lack a model, are ignored.
func (v *Vault) SetFallbackProviders(entries []FallbackProvider) error {
	if len(entries) == 0 {
		if _, err := os.Stat(v.ConfigFile()); errors.Is(err, os.ErrNotExist) {
			return nil // nothing to clear
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return editYAML(v.ConfigFile(), func(root *yaml.Node) error {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		if cur := mapGet(root, "fallback_providers"); cur != nil && cur.Kind == yaml.SequenceNode {
			for _, e := range cur.Content {
				if e.Kind == yaml.MappingNode && strings.HasPrefix(scalarValue(mapGet(e, "provider")), ManagedProviderPrefix) {
					continue // replaced below
				}
				seq.Content = append(seq.Content, e)
			}
		}
		seen := map[string]bool{}
		for _, fb := range entries {
			fb.Provider, fb.Model = strings.TrimSpace(fb.Provider), strings.TrimSpace(fb.Model)
			if !strings.HasPrefix(fb.Provider, ManagedProviderPrefix) || fb.Model == "" || seen[fb.Provider+"|"+fb.Model] {
				continue
			}
			seen[fb.Provider+"|"+fb.Model] = true
			e := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			mapSet(e, "provider", strNode(fb.Provider))
			mapSet(e, "model", strNode(fb.Model))
			seq.Content = append(seq.Content, e)
		}
		if len(seq.Content) == 0 {
			mapDelete(root, "fallback_providers")
			return nil
		}
		mapSet(root, "fallback_providers", seq)
		return nil
	})
}
