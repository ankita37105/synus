package gateway

import (
	"strings"
	"unicode/utf8"

	"github.com/nexus/engine/internal/contracts"
)

// price is a model's wholesale rate in US dollars per one million tokens.
type price struct {
	inPerM  float64 // input (prompt) tokens
	outPerM float64 // output (completion) tokens
}

// pricing maps a normalized model-id prefix to its rate. Lookup prefers an
// exact match, then the longest matching prefix, so "gpt-4o-mini" beats
// "gpt-4o" beats "gpt-4", and "o1-pro" beats "o1". Premium variants whose ids
// prefix-match a cheaper sibling MUST have their own explicit entry.
//
// Rates are indicative wholesale USD / 1M tokens and are easy to update in one
// place as providers change list prices.
var pricing = map[string]price{
	// OpenAI
	"gpt-4o-mini":  {inPerM: 0.15, outPerM: 0.60},
	"gpt-4o":       {inPerM: 2.50, outPerM: 10.00},
	"chatgpt-4o":   {inPerM: 5.00, outPerM: 15.00},
	"gpt-4.1-nano": {inPerM: 0.10, outPerM: 0.40},
	"gpt-4.1-mini": {inPerM: 0.40, outPerM: 1.60},
	"gpt-4.1":      {inPerM: 2.00, outPerM: 8.00},
	"gpt-4.5":      {inPerM: 75.00, outPerM: 150.00},
	"gpt-4-turbo":  {inPerM: 10.00, outPerM: 30.00},
	"gpt-4-32k":    {inPerM: 60.00, outPerM: 120.00},
	"gpt-4":        {inPerM: 30.00, outPerM: 60.00},
	"gpt-3.5":      {inPerM: 0.50, outPerM: 1.50},
	"o1-mini":      {inPerM: 1.10, outPerM: 4.40},
	"o1-pro":       {inPerM: 150.00, outPerM: 600.00},
	"o1":           {inPerM: 15.00, outPerM: 60.00},
	"o3-mini":      {inPerM: 1.10, outPerM: 4.40},
	"o3-pro":       {inPerM: 20.00, outPerM: 80.00},
	"o3":           {inPerM: 2.00, outPerM: 8.00},
	"o4-mini":      {inPerM: 1.10, outPerM: 4.40},

	// Anthropic
	"claude-3-haiku":    {inPerM: 0.25, outPerM: 1.25},
	"claude-3-5-haiku":  {inPerM: 0.80, outPerM: 4.00},
	"claude-haiku":      {inPerM: 1.00, outPerM: 5.00},
	"claude-3-sonnet":   {inPerM: 3.00, outPerM: 15.00},
	"claude-3-5-sonnet": {inPerM: 3.00, outPerM: 15.00},
	"claude-3-7-sonnet": {inPerM: 3.00, outPerM: 15.00},
	"claude-sonnet":     {inPerM: 3.00, outPerM: 15.00},
	"claude-3-opus":     {inPerM: 15.00, outPerM: 75.00},
	"claude-opus":       {inPerM: 15.00, outPerM: 75.00},
}

// fallbackPrice is used when a model id matches no known prefix. It is the
// most expensive input and output rate in the table, so an unknown (possibly
// premium) model can never be under-metered.
var fallbackPrice = maxPrice(pricing)

// maxPrice returns the per-dimension maximum rate across a pricing table.
func maxPrice(tbl map[string]price) price {
	var m price
	for _, p := range tbl {
		if p.inPerM > m.inPerM {
			m.inPerM = p.inPerM
		}
		if p.outPerM > m.outPerM {
			m.outPerM = p.outPerM
		}
	}
	return m
}

// priceFor returns the rate for a model: exact match first, then the longest
// matching prefix, else the conservative fallback. For an OpenRouter-namespaced
// id ("vendor/model") the vendor prefix is dropped first.
func priceFor(model string) price {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	if p, ok := pricing[m]; ok {
		return p
	}

	best := ""
	for prefix := range pricing {
		if strings.HasPrefix(m, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best == "" {
		return fallbackPrice
	}
	return pricing[best]
}

// EstimateMicroUSD returns the cost in micro-USD of a request with the given
// token counts, using the gateway's pricing table (including the conservative
// fallback for unknown models). Pure; safe for use by other packages.
func EstimateMicroUSD(model string, inTok, outTok int) int64 {
	return costMicroUSD(model, inTok, outTok)
}

// costMicroUSD computes the total cost of a request in micro-USD (1e-6 USD),
// the unit the billing store debits in.
//
// cost_usd       = inTok/1e6 * inPerM + outTok/1e6 * outPerM
// cost_microusd  = cost_usd * 1e6 = inTok*inPerM + outTok*outPerM
func costMicroUSD(model string, inTok, outTok int) int64 {
	p := priceFor(model)
	micro := float64(inTok)*p.inPerM + float64(outTok)*p.outPerM
	if micro < 0 {
		return 0
	}
	return int64(micro + 0.5) // round to nearest micro-USD
}

// estimateTokens approximates a token count from text when the upstream does
// not report usage. Uses the common ~4-characters-per-token rule of thumb.
func estimateTokens(s string) int {
	if s == "" {
		return 0
	}
	n := utf8.RuneCountInString(s)
	t := (n + 3) / 4
	if t < 1 {
		t = 1
	}
	return t
}

// estimateMessagesTokens estimates the prompt-side token count across a set of
// messages, adding a small per-message overhead for role framing.
func estimateMessagesTokens(msgs []contracts.Message) int {
	total := 0
	for _, m := range msgs {
		total += estimateTokens(m.Content) + 4
	}
	return total
}
