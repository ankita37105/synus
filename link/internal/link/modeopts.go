package link

// withModeOptions adds the per-mode model options to a run's options: Deep asks the agent for
// high reasoning effort (the agent clamps it to what the provider accepts and ignores it for
// models without reasoning). Other modes leave the options as they are.
func withModeOptions(mode string, opts map[string]any) map[string]any {
	if mode != "deep" && mode != "team" {
		return opts
	}
	out := make(map[string]any, len(opts)+1)
	for k, v := range opts {
		out[k] = v
	}
	out["reasoning"] = map[string]any{"enabled": true, "effort": "high"}
	return out
}
