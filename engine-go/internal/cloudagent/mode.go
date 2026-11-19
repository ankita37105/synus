package cloudagent

import "strings"

// Deep mode: the user asked for a careful, checked answer. The cloud agent
// tells the model to plan and verify, asks reasoning models for high effort
// and allows more tool steps.
const (
	deepMaxSteps = 50

	deepHint = "\nThe user chose Deep mode. Work carefully and thoroughly: for anything beyond a simple question, first write a short plan, " +
		"then work through it step by step with tools (search and read sources rather than guessing), verify your results, " +
		"and double-check before giving the final answer. Be complete; say what you checked.\n"
)

func isDeep(mode string) bool {
	m := strings.ToLower(mode)
	return m == "deep" || m == "team" // team: old data, treated as deep
}

// modeEffort is the reasoning effort for a mode ("" = provider default).
func modeEffort(mode string) string {
	if isDeep(mode) {
		return "high"
	}
	return ""
}

func modeSteps(mode string) int {
	if isDeep(mode) {
		return deepMaxSteps
	}
	return MaxSteps
}
