package vault

import (
	"encoding/hex"
	"errors"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// TaskProviderPrefix starts the secret id of a per-task hub provider entry ("tk_<task id>").
const TaskProviderPrefix = "tk_"

// TaskProviderIDs lists the secret ids of the per-task provider entries in config.yaml.
func (v *Vault) TaskProviderIDs() ([]string, error) {
	data, err := os.ReadFile(v.ConfigFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil
	}
	p := providersMap(doc.Content[0], false)
	if p == nil {
		return nil, nil
	}
	var ids []string
	for i := 0; i+1 < len(p.Content); i += 2 {
		name := p.Content[i].Value
		if !strings.HasPrefix(name, "synus-") {
			continue
		}
		raw, err := hex.DecodeString(strings.TrimPrefix(name, "synus-"))
		if err != nil || !strings.HasPrefix(string(raw), TaskProviderPrefix) || checkID(string(raw)) != nil {
			continue
		}
		ids = append(ids, string(raw))
	}
	sort.Strings(ids)
	return ids, nil
}

// SweepTaskProviders deletes every per-task provider entry (and its key) whose task id is not in
// keep. A crash of synus-link leaves these behind, each holding a scoped hub token.
// It returns the ids it removed.
func (v *Vault) SweepTaskProviders(keep map[string]bool) ([]string, error) {
	ids, err := v.TaskProviderIDs()
	if err != nil {
		return nil, err
	}
	var removed []string
	var errs []error
	for _, id := range ids {
		if keep[strings.TrimPrefix(id, TaskProviderPrefix)] {
			continue
		}
		if err := v.Delete(id); err != nil {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, id)
	}
	return removed, errors.Join(errs...)
}
