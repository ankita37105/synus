package vault

import (
	"errors"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/synus/link/internal/fsutil"
)

// editYAML loads path (comments preserved), lets fn mutate the root mapping, and writes it back.
func editYAML(path string, fn func(root *yaml.Node) error) error {
	defer fsutil.LockPath(path)()
	var doc yaml.Node
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return err
		}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return errors.New("config.yaml root is not a mapping")
	}
	if err := fn(root); err != nil {
		return err
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, out, 0o600)
}

func mapGet(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapSet(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, val)
}

func mapDelete(m *yaml.Node, key string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return true
		}
	}
	return false
}

func providersMap(root *yaml.Node, create bool) *yaml.Node {
	p := mapGet(root, "providers")
	if p == nil || p.Kind != yaml.MappingNode {
		if !create {
			return nil
		}
		p = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(root, "providers", p)
	}
	return p
}

func strNode(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

func setProvider(path, name, label, baseURL, keyEnv, model string) error {
	return editYAML(path, func(root *yaml.Node) error {
		entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if label != "" {
			mapSet(entry, "name", strNode(label))
		}
		mapSet(entry, "api", strNode(baseURL))
		mapSet(entry, "key_env", strNode(keyEnv))
		if model != "" {
			mapSet(entry, "model", strNode(model))
		}
		providers := providersMap(root, true)
		mapSet(providers, name, entry)
		ensureDefault(root, providers, name, model)
		return nil
	})
}

// modelBlock returns the top-level `model:` mapping, converting a legacy scalar
// (`model: some-id`) into {default: some-id}. It is created when create is set.
func modelBlock(root *yaml.Node, create bool) *yaml.Node {
	m := mapGet(root, "model")
	switch {
	case m != nil && m.Kind == yaml.MappingNode:
		return m
	case m != nil && m.Kind == yaml.ScalarNode && m.Value != "" && create:
		nm := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(nm, "default", strNode(m.Value))
		mapSet(root, "model", nm)
		return nm
	case create:
		nm := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(root, "model", nm)
		return nm
	}
	return nil
}

func scalarValue(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return strings.TrimSpace(n.Value)
}

// defaultUsable reports whether model.provider names something the agent can resolve:
// non-empty and, for a synus-managed/custom named provider, still present in providers.
func defaultUsable(root, providers *yaml.Node) bool {
	mb := modelBlock(root, false)
	if mb == nil {
		return false
	}
	p := scalarValue(mapGet(mb, "provider"))
	if p == "" {
		return false
	}
	name := strings.TrimPrefix(p, "custom:")
	if name != p || strings.HasPrefix(p, "synus-") {
		return providers != nil && mapGet(providers, name) != nil
	}
	return true
}

// ensureDefault points model.provider/model.default at provider name when the config has
// no usable default (fresh node: the agent resolves the default provider before the
// per-request one). An existing usable default is never overridden.
func ensureDefault(root, providers *yaml.Node, name, model string) {
	if defaultUsable(root, providers) {
		return
	}
	mb := modelBlock(root, true)
	if model != "" || scalarValue(mapGet(mb, "provider")) != "" {
		// a dangling default model belongs to the vanished provider
		mapSet(mb, "default", strNode(model))
	}
	mapSet(mb, "provider", strNode("custom:"+name))
}

func deleteProvider(path, name string, remaining []string) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return editYAML(path, func(root *yaml.Node) error {
		p := providersMap(root, false)
		if p != nil {
			mapDelete(p, name)
		}
		if !defaultUsable(root, p) {
			// The default pointed at the removed provider (or nothing): re-point to another
			// remaining model secret, or clear it.
			repointDefault(root, p, remaining)
		}
		if p != nil && len(p.Content) == 0 {
			mapDelete(root, "providers")
		}
		return nil
	})
}

func repointDefault(root, providers *yaml.Node, remaining []string) {
	mb := modelBlock(root, false)
	for _, id := range remaining {
		name := ProviderName(id)
		if providers == nil || mapGet(providers, name) == nil {
			continue
		}
		mb = modelBlock(root, true)
		mapSet(mb, "provider", strNode("custom:"+name))
		mapSet(mb, "default", strNode(scalarValue(mapGet(mapGet(providers, name), "model"))))
		return
	}
	if mb != nil {
		if p := scalarValue(mapGet(mb, "provider")); strings.HasPrefix(strings.TrimPrefix(p, "custom:"), "synus-") {
			mapSet(mb, "provider", strNode(""))
		}
	}
}
