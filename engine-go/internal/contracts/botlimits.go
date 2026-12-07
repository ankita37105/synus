package contracts

import (
	"strings"
	"unicode/utf8"
)

// Bot field limits and validators shared by the HTTP routes (POST/PATCH
// /api/bots) and the agent path (orch.CreateBotFor, the create_bot tool).
const (
	MaxBotNameLen         = 40
	MaxBotLabelLen        = 24
	MaxBotInstructionsLen = 8000
	MaxBotsPerUser        = 200
	// DefaultBotShape is the avatar shape of a bot created without one.
	DefaultBotShape = "orb"
)

// BotFieldError is a rejected bot field with the stable API error code.
type BotFieldError struct {
	Code    string
	Message string
}

func (e *BotFieldError) Error() string { return e.Code + ": " + e.Message }

// CleanBotName trims name and checks it is 1..MaxBotNameLen characters.
func CleanBotName(name string) (string, *BotFieldError) {
	n := strings.TrimSpace(name)
	if n == "" || utf8.RuneCountInString(n) > MaxBotNameLen {
		return "", &BotFieldError{Code: "invalid_name", Message: "name must be 1-40 characters"}
	}
	return n, nil
}

// CleanBotLabel trims the role chip and checks it is at most MaxBotLabelLen characters.
func CleanBotLabel(label string) (string, *BotFieldError) {
	l := strings.TrimSpace(label)
	if utf8.RuneCountInString(l) > MaxBotLabelLen {
		return "", &BotFieldError{Code: "invalid_label", Message: "label must be at most 24 characters"}
	}
	return l, nil
}

// CheckBotInstructions checks the instructions are at most MaxBotInstructionsLen characters.
func CheckBotInstructions(instructions string) *BotFieldError {
	if utf8.RuneCountInString(instructions) > MaxBotInstructionsLen {
		return &BotFieldError{Code: "invalid_instructions", Message: "instructions must be at most 8000 characters"}
	}
	return nil
}
