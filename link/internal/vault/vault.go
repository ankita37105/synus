package vault

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/synus/link/internal/envfile"
	"github.com/synus/link/internal/fsutil"
	"github.com/synus/link/internal/vaultd"
)

// Vault writes decrypted secrets under the agent home. Safe for concurrent use.
type Vault struct {
	Home string
	mu   sync.Mutex
}

// ModelMeta is the non-secret metadata of a model secret.
type ModelMeta struct {
	Provider     string `json:"provider"`
	BaseURL      string `json:"base_url,omitempty"`
	DefaultModel string `json:"default_model,omitempty"`
}

// EnvMeta is the non-secret metadata of an env secret.
type EnvMeta struct {
	SiteURL string `json:"site_url"`
	Note    string `json:"note,omitempty"`
}

// EnvCreds is the decrypted payload of an env secret.
type EnvCreds struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Extra    string `json:"extra"`
}

// EnvEntry is one record in secrets/env.json.
type EnvEntry struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	SiteURL  string `json:"site_url"`
	Username string `json:"username"`
	Password string `json:"password"`
	Extra    string `json:"extra"`
}

// EnvFile is $SYNUS_HOME/.env.
func (v *Vault) EnvFile() string { return filepath.Join(v.Home, ".env") }

// ConfigFile is $SYNUS_HOME/config.yaml.
func (v *Vault) ConfigFile() string { return filepath.Join(v.Home, "config.yaml") }

// SecretsDir is $SYNUS_HOME/secrets.
func (v *Vault) SecretsDir() string { return filepath.Join(v.Home, "secrets") }

// EnvJSON is $SYNUS_HOME/secrets/env.json.
func (v *Vault) EnvJSON() string { return filepath.Join(v.SecretsDir(), "env.json") }

// PutModel stores a provider key in the managed .env block and registers a named provider.
func (v *Vault) PutModel(id, label string, meta ModelMeta, apiKey string) error {
	if err := checkID(id); err != nil {
		return err
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return CodeAPIKeyEmpty
	}
	base, err := ResolveBaseURL(meta.Provider, meta.BaseURL)
	if err != nil {
		return err
	}
	if meta.Provider == HubProviderKind {
		// Hub-stored key served through the hub LLM proxy (hubproxy.go): apiKey is the LLM-only hub token (snl_...), never the node token.
		return v.putHubProxy(id, base, apiKey, meta.DefaultModel)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	keyEnv := EnvVarName(id)
	if err := envfile.UpdateManaged(v.EnvFile(), func(vars map[string]string) error {
		vars[keyEnv] = apiKey
		return nil
	}); err != nil {
		return fmt.Errorf("write env file: %w", err)
	}
	if err := setProvider(v.ConfigFile(), ProviderName(id), label, base, keyEnv, meta.DefaultModel); err != nil {
		return fmt.Errorf("update config.yaml: %w", err)
	}
	return nil
}

// PutEnv merges one website login into secrets/env.json.
func (v *Vault) PutEnv(id, label string, meta EnvMeta, c EnvCreds) error {
	if err := checkID(id); err != nil {
		return err
	}
	if vaultd.Installed() {
		return putEnvVaultd(id, label, meta, c)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	entries, err := v.readEnvJSON()
	if err != nil {
		return err
	}
	e := EnvEntry{ID: id, Label: label, SiteURL: meta.SiteURL, Username: c.Username, Password: c.Password, Extra: c.Extra}
	replaced := false
	for i := range entries {
		if entries[i].ID == id {
			entries[i], replaced = e, true
		}
	}
	if !replaced {
		entries = append(entries, e)
	}
	return v.writeEnvJSON(entries)
}

// Delete removes every trace of a secret (model or env). Missing secrets are not an error.
func (v *Vault) Delete(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	// A per-task hub route is a model entry, never a website login, so synus-vaultd holds nothing for
	// it. Skipping the call also matters because Delete often runs as the agent user (spool jobs),
	// which vaultd does not allow to call delete_env: that refusal used to abort the whole delete and
	// left dead task routes (and their tokens) in config.yaml.
	if vaultd.Running() && !IsTaskRouteID(id) {
		if err := deleteEnvVaultd(id); err != nil {
			var ve *vaultd.Error
			if !errors.As(err, &ve) || ve.Code != "unauthorized_peer" {
				return err
			}
			// This uid may not touch vaultd logins: the link removes those itself. Still clean up
			// the agent-side traces below.
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.deletePlatformToken(id); err != nil {
		return err
	}
	keyEnv := EnvVarName(id)
	if _, err := os.Stat(v.EnvFile()); err == nil {
		if err := envfile.UpdateManaged(v.EnvFile(), func(vars map[string]string) error {
			delete(vars, keyEnv)
			return nil
		}); err != nil {
			return fmt.Errorf("update env file: %w", err)
		}
	}
	if err := deleteProvider(v.ConfigFile(), ProviderName(id), v.remainingModels(id)); err != nil {
		return fmt.Errorf("update config.yaml: %w", err)
	}
	entries, err := v.readEnvJSON()
	if err != nil {
		return err
	}
	kept := entries[:0]
	for _, e := range entries {
		if e.ID != id {
			kept = append(kept, e)
		}
	}
	if len(kept) != len(entries) {
		return v.writeEnvJSON(kept)
	}
	return nil
}

// WipeAll removes all secret material: env.json, the managed .env block and synus-* providers.
func (v *Vault) WipeAll() error {
	if vaultd.Installed() {
		wipeVaultd()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	var errs []error
	if err := os.RemoveAll(v.SecretsDir()); err != nil {
		errs = append(errs, err)
	}
	if _, err := os.Stat(v.EnvFile()); err == nil {
		errs = append(errs, envfile.UpdateManaged(v.EnvFile(), func(vars map[string]string) error {
			for k := range vars {
				delete(vars, k)
			}
			return nil
		}))
		// A bot platform whose token is gone must not stay switched on.
		errs = append(errs, setGatewayEnv(v.EnvFile(), nil))
	}
	if _, err := os.Stat(v.ConfigFile()); err == nil {
		errs = append(errs, editYAML(v.ConfigFile(), func(root *yaml.Node) error {
			if p := providersMap(root, false); p != nil {
				for i := 0; i+1 < len(p.Content); {
					if strings.HasPrefix(p.Content[i].Value, "synus-") {
						p.Content = append(p.Content[:i], p.Content[i+2:]...)
						continue
					}
					i += 2
				}
				if len(p.Content) == 0 {
					mapDelete(root, "providers")
				}
			}
			if mb := modelBlock(root, false); mb != nil {
				if p := scalarValue(mapGet(mb, "provider")); strings.HasPrefix(strings.TrimPrefix(p, "custom:"), "synus-") {
					mapSet(mb, "provider", strNode(""))
				}
			}
			return removeConnectorsYAML(root)
		}))
	}
	return errors.Join(errs...)
}

func (v *Vault) readEnvJSON() ([]EnvEntry, error) {
	data, err := os.ReadFile(v.EnvJSON())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []EnvEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("parse env.json: %w", err)
	}
	return entries, nil
}

func (v *Vault) writeEnvJSON(entries []EnvEntry) error {
	if entries == nil {
		entries = []EnvEntry{}
	}
	if err := os.MkdirAll(v.SecretsDir(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(v.EnvJSON(), data, 0o600)
}

// ReadEnvEntries returns the stored env credentials (used by synus-secrets).
func (v *Vault) ReadEnvEntries() ([]EnvEntry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.readEnvJSON()
}

// HasModel reports whether a model key for id is currently in the managed .env block.
func (v *Vault) HasModel(id string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, err := envfile.Managed(v.EnvFile())
	if err != nil {
		return false
	}
	_, ok := m[EnvVarName(id)]
	return ok
}

// remainingModels lists the secret ids (hex-decoded from the managed .env block) that
// still hold a model key, excluding skip, sorted. Caller holds v.mu.
func (v *Vault) remainingModels(skip string) []string {
	m, err := envfile.Managed(v.EnvFile())
	if err != nil {
		return nil
	}
	var ids []string
	for k := range m {
		if !strings.HasPrefix(k, "SYNUS_KEY_") {
			continue
		}
		raw, err := hex.DecodeString(strings.TrimPrefix(k, "SYNUS_KEY_"))
		if err != nil || string(raw) == skip || checkID(string(raw)) != nil {
			continue
		}
		ids = append(ids, string(raw))
	}
	sort.Strings(ids)
	return ids
}
