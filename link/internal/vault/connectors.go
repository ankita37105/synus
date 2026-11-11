package vault

import (
	"errors"
	"net/url"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/synus/link/internal/envfile"
)

const (
	// ConnectorsServerName is the mcp_servers entry that points at the hub's connector endpoint.
	ConnectorsServerName = "synus-connectors"
	// ConnectorsTokenEnv is the managed .env variable that holds the connector token.
	ConnectorsTokenEnv = "SYNUS_CONNECTORS_TOKEN"

	// CodeConnectorsInvalid is returned for an unusable mcp url or token in push_config.
	CodeConnectorsInvalid = CodeError("connectors_config_invalid")
)

// PutConnectors stores the connector token in the managed .env block and declares the
// synus-connectors MCP server (HTTP transport) in config.yaml. The token is never written
// to config.yaml: the Authorization header references the env var, which the agent
// resolves from .env at connect time.
func (v *Vault) PutConnectors(rawURL, token string) error {
	rawURL, token = strings.TrimSpace(rawURL), strings.TrimSpace(token)
	if err := checkConnectorsURL(rawURL); err != nil || token == "" || envfile.ValidateValue(token) != nil {
		return CodeConnectorsInvalid
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := envfile.UpdateManaged(v.EnvFile(), func(vars map[string]string) error {
		vars[ConnectorsTokenEnv] = token
		return nil
	}); err != nil {
		return err
	}
	return editYAML(v.ConfigFile(), func(root *yaml.Node) error {
		servers := mapGet(root, "mcp_servers")
		if servers == nil || servers.Kind != yaml.MappingNode {
			servers = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			mapSet(root, "mcp_servers", servers)
		}
		headers := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(headers, "Authorization", strNode("Bearer ${"+ConnectorsTokenEnv+"}"))
		entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapSet(entry, "url", strNode(rawURL))
		mapSet(entry, "headers", headers)
		mapSet(servers, ConnectorsServerName, entry)
		return nil
	})
}

// RemoveConnectors deletes the synus-connectors entry and its token. Missing pieces are not an error.
func (v *Vault) RemoveConnectors() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.removeConnectorsLocked()
}

func (v *Vault) removeConnectorsLocked() error {
	var errs []error
	if _, err := os.Stat(v.ConfigFile()); err == nil {
		errs = append(errs, editYAML(v.ConfigFile(), removeConnectorsYAML))
	}
	if _, err := os.Stat(v.EnvFile()); err == nil {
		errs = append(errs, envfile.UpdateManaged(v.EnvFile(), func(vars map[string]string) error {
			delete(vars, ConnectorsTokenEnv)
			return nil
		}))
	}
	return errors.Join(errs...)
}

func removeConnectorsYAML(root *yaml.Node) error {
	servers := mapGet(root, "mcp_servers")
	if servers == nil || servers.Kind != yaml.MappingNode {
		return nil
	}
	mapDelete(servers, ConnectorsServerName)
	if len(servers.Content) == 0 {
		mapDelete(root, "mcp_servers")
	}
	return nil
}

func checkConnectorsURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("invalid url")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return errors.New("url must be https")
	}
	if strings.ContainsAny(raw, "$\r\n ") {
		return errors.New("invalid url")
	}
	return nil
}
