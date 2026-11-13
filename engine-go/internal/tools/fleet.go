package tools

import (
	"encoding/json"
	"fmt"
	"strings"
)

// IsFleetTool reports whether name is one of the server (fleet) tools. They are
// implemented by the cloud agent through its FleetAPI (cloudagent/fleet_tools.go),
// not by Set.Call, so Known does not include them.
func IsFleetTool(name string) bool {
	switch name {
	case "list_servers", "run_on_server", "run_on_servers", "collect", "stop":
		return true
	}
	return false
}

// describeFleet is the step title of a fleet tool call.
func describeFleet(name string, args json.RawMessage) (title, detail string) {
	var a struct {
		Server string `json:"server"`
		Tag    string `json:"tag"`
		Goal   string `json:"goal"`
		Lanes  []struct {
			Server string `json:"server"`
			Tag    string `json:"tag"`
		} `json:"lanes"`
		TaskIDs []string `json:"task_ids"`
	}
	_ = json.Unmarshal(args, &a)
	target := func(server, tag string) string {
		if server != "" {
			return server
		}
		if tag != "" {
			return "tag " + strings.TrimPrefix(tag, "tag:")
		}
		return "a server"
	}
	switch name {
	case "list_servers":
		return "Listing your servers", ""
	case "run_on_server":
		return "Running on " + clipRunes(target(a.Server, a.Tag), 60), clipRunes(a.Goal, 200)
	case "run_on_servers":
		return fmt.Sprintf("Running on %d servers", len(a.Lanes)), ""
	case "collect":
		return "Collecting results", ""
	}
	return "Stopping a server task", ""
}
