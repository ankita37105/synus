package llm

import "strings"

// quotaPhrases are the words providers use when a plan or daily quota is used
// up (as opposed to a short per-minute rate limit). Lower case.
var quotaPhrases = []string{
	"insufficient_quota", "quota", "daily limit", "daily request limit", "per day",
	"requests per day", "tokens per day", "upgrade your plan", "upgrade plan",
	"plan limit", "out of credits", "insufficient credits", "billing",
	"exceeded your current", "reset at 00:00", "monthly limit", "weekly limit",
}

// shortLimitPhrases mark a per-minute/second rate limit: a generic "limit
// reached" with one of these is a short limit, not a used-up quota.
var shortLimitPhrases = []string{"per min", "per minute", "per second", "rpm", "tpm", "try again in"}

// IsQuotaError reports whether a provider error means the key's plan quota
// is used up: HTTP 402, or HTTP 429 whose message says so (daily limit,
// quota, upgrade your plan...). Every model on the key shares that quota, so
// callers should move to another key rather than another model on the same key.
func IsQuotaError(status int, msg string) bool {
	if status == 402 {
		return true
	}
	if status != 429 {
		return false
	}
	m := strings.ToLower(msg)
	// httpError adds this hint to every 429; it says nothing about the quota.
	m = strings.ReplaceAll(m, "rate limited or out of quota", "")
	for _, p := range quotaPhrases {
		if strings.Contains(m, p) {
			return true
		}
	}
	if strings.Contains(m, "limit reached") || strings.Contains(m, "limit exceeded") {
		for _, p := range shortLimitPhrases {
			if strings.Contains(m, p) {
				return false
			}
		}
		return true
	}
	return false
}
