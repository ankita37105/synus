package vaultd

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Redactor replaces known secret values (and their common encodings) and well-known
// token shapes in text. Replacement text is «vault:<label>.<field>».
type Redactor struct {
	pairs []redactPair // longest needle first
}

type redactPair struct{ needle, repl string }

// NewRedactor builds a redactor from marker -> value (marker is "label.field").
func NewRedactor() *Redactor { return &Redactor{} }

// Add registers a secret value under marker. Empty values are ignored.
func (r *Redactor) Add(marker, value string) {
	if value == "" {
		return
	}
	repl := "«vault:" + marker + "»"
	seen := map[string]bool{}
	add := func(n string) {
		if n != "" && !seen[n] {
			seen[n] = true
			r.pairs = append(r.pairs, redactPair{n, repl})
		}
	}
	b := []byte(value)
	add(value)
	add(url.QueryEscape(value))
	add(url.PathEscape(value))
	add(base64.StdEncoding.EncodeToString(b))
	add(base64.RawStdEncoding.EncodeToString(b))
	add(base64.URLEncoding.EncodeToString(b))
	add(base64.RawURLEncoding.EncodeToString(b))
	add(hex.EncodeToString(b))
	add(strings.ToUpper(hex.EncodeToString(b)))
	if j, err := json.Marshal(value); err == nil && len(j) >= 2 {
		add(string(j[1 : len(j)-1]))
	}
	sort.SliceStable(r.pairs, func(i, j int) bool { return len(r.pairs[i].needle) > len(r.pairs[j].needle) })
}

var tokenPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{30,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{40,}`),
	regexp.MustCompile(`xox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]{20,}`),
}

// Redact returns s with every known value and token pattern replaced and the number of
// replacements made.
func (r *Redactor) Redact(s string) (string, int) {
	n := 0
	for _, p := range r.pairs {
		if c := strings.Count(s, p.needle); c > 0 {
			n += c
			s = strings.ReplaceAll(s, p.needle, p.repl)
		}
	}
	for _, re := range tokenPatterns {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			if strings.HasPrefix(m, "«vault:") {
				return m
			}
			n++
			return "«redacted»"
		})
	}
	return s, n
}

// MaskError redacts known values from an error text (no URL or header detail is added here).
func (r *Redactor) MaskError(err error) string {
	s, _ := r.Redact(err.Error())
	return s
}
