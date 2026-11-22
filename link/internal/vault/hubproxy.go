package vault

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Hub LLM proxy provider (decision 2). A run whose model secret is stored on the
// hub (not in this vault) is served through the hub: the agent gets an
// OpenAI-compatible provider entry whose base URL is the hub's proxy, whose
// API key is the node's LLM-only hub token (snl_..., never the node token) and
// whose X-Synus-Secret-Id header names the hub-stored key. The entry is named
// like any model secret (ProviderName(id)), so run requests, deletes and default
// selection need no special cases.
//
// The agent can read config.yaml, so only the LLM-only token (valid solely for
// the hub's /api/node/llm/* proxy) may be written there. The node token is the
// node's whole identity and must never be.

// HubLLMTokenPrefix starts every LLM-only hub token.
const HubLLMTokenPrefix = "snl_"

// CodeHubTokenInvalid rejects a hub proxy credential that is not an LLM-only token.
const CodeHubTokenInvalid = CodeError("hub_token_invalid")

// HubProviderKind is the pseudo provider in a ModelMeta that selects this path;
// ModelMeta.BaseURL is then the hub's proxy URL (see HubProxyURL).
const HubProviderKind = "synus-hub"

// HubProviderLabel is the display name of the provider entry.
const HubProviderLabel = "synus-hub"

// HubSecretHeader names the hub-stored key; the hub checks it belongs to the node's owner.
const HubSecretHeader = "X-Synus-Secret-Id"

const hubProxyPath = "/api/node/llm/openai/v1"

// HubProxyURL is the OpenAI-compatible base URL of the hub's LLM proxy.
func HubProxyURL(hubURL string) string {
	return strings.TrimRight(strings.TrimSpace(hubURL), "/") + hubProxyPath
}

// putHubProxy registers (or refreshes) the provider entry for hub-stored key id.
// baseURL has already been validated by ResolveBaseURL.
func (v *Vault) putHubProxy(id, baseURL, llmToken, model string) error {
	llmToken = strings.TrimSpace(llmToken)
	if llmToken != "" && !strings.HasPrefix(llmToken, HubLLMTokenPrefix) {
		return CodeHubTokenInvalid
	}
	if llmToken == "" {
		return CodeAPIKeyEmpty
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	err := editYAML(v.ConfigFile(), func(root *yaml.Node) error {
		entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(entry, "name", strNode(HubProviderLabel))
		mapSet(entry, "api", strNode(baseURL))
		mapSet(entry, "api_key", strNode(llmToken))
		if model != "" {
			mapSet(entry, "model", strNode(model))
		}
		// A per-task route sends no X-Synus-Secret-Id: its scoped token alone names the key (the hub
		// ignores "tk_<own task>"). Every hub route shares one base URL and the agent looks extra
		// headers up by URL, so a header here would hand concurrent runs the first task's id.
		if !IsTaskRouteID(id) {
			hdr := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			mapSet(hdr, HubSecretHeader, strNode(id))
			mapSet(entry, "extra_headers", hdr)
		}
		providers := providersMap(root, true)
		mapSet(providers, ProviderName(id), entry)
		// A per-task route ("tk_<task>") carries a token that dies with its task: never make it the
		// agent's default model, or every later run without its own route (gateway, cron, a run whose
		// route was not applied) calls the hub with a finished task's token and gets 403.
		if !IsTaskRouteID(id) {
			ensureDefault(root, providers, ProviderName(id), model)
		} else if mb := modelBlock(root, false); mb != nil &&
			strings.TrimPrefix(scalarValue(mapGet(mb, "provider")), "custom:") == ProviderName(id) {
			mapSet(mb, "provider", strNode(""))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("update config.yaml: %w", err)
	}
	return nil
}

// TaskRouteIDPrefix marks the link's per-task hub model routes (link: taskProviderID).
const TaskRouteIDPrefix = "tk_"

// IsTaskRouteID reports whether id names a per-task hub model route: a model entry whose scoped
// token lives only as long as its task. Such ids are never website logins in synus-vaultd.
func IsTaskRouteID(id string) bool { return strings.HasPrefix(id, TaskRouteIDPrefix) }
