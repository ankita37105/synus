package llm

import "testing"

func TestIsQuotaError(t *testing.T) {
	cases := []struct {
		status int
		msg    string
		want   bool
	}{
		{429, "Request limit reached. Please upgrade your plan or wait for the daily limit to reset at 00:00 UTC.", true},
		{429, "custom returned 429 (rate limited or out of quota): You exceeded your current quota", true},
		{429, `{"error":{"code":"insufficient_quota"}}`, true},
		{429, "Rate limit reached for gpt-4 on tokens per min (TPM): Limit 10000", false},
		{429, "custom returned 429 (rate limited or out of quota): slow down", false},
		{429, "Too many requests, try again in 20s", false},
		{402, "Payment required", true},
		{500, "daily limit", false},
		{400, "quota", false},
	}
	for _, c := range cases {
		if got := IsQuotaError(c.status, c.msg); got != c.want {
			t.Errorf("IsQuotaError(%d, %q) = %v, want %v", c.status, c.msg, got, c.want)
		}
	}
}
