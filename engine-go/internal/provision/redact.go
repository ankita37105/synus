package provision

import (
	"regexp"
	"strings"
)

const redacted = "[redacted]"

var (
	reKV      = regexp.MustCompile(`(?i)\b(pass(?:word|wd|phrase)?|secret|token|api[_-]?key|authorization)(\s*[=:]\s*)\S+`)
	reBearer  = regexp.MustCompile(`(?i)\bbearer\s+\S+`)
	reKeyHdr  = regexp.MustCompile(`-----(BEGIN|END)[A-Z0-9 ]*-----`)
	reLongTok = regexp.MustCompile(`[A-Za-z0-9_\-+/=]{32,}`)
	rePrefix  = regexp.MustCompile(`\b(?:snt|sk|pk|ghp|xox[a-z])[_-][A-Za-z0-9_\-]{8,}`)
)

// maxLogLine bounds one streamed log line.
const maxLogLine = 400

// Redactor scrubs secrets out of text before it reaches logs or sync events.
type Redactor struct {
	literals []string
}

// NewRedactor builds a redactor that also removes every given literal (the
// actual password, passphrase, join token, ...).
func NewRedactor(literals ...string) *Redactor {
	r := &Redactor{}
	for _, l := range literals {
		r.Add(l)
	}
	return r
}

// Add registers another literal secret (ignored when shorter than 4 bytes to
// avoid blanking ordinary text).
func (r *Redactor) Add(lit string) {
	lit = strings.TrimSpace(lit)
	if len(lit) < 4 {
		return
	}
	r.literals = append(r.literals, lit)
	// Multi-line literals (PEM keys): redact each long line individually too.
	if strings.Contains(lit, "\n") {
		for _, ln := range strings.Split(lit, "\n") {
			if ln = strings.TrimSpace(ln); len(ln) >= 4 {
				r.literals = append(r.literals, ln)
			}
		}
	}
}

// Line redacts one line of output and bounds its length.
func (r *Redactor) Line(s string) string {
	s = strings.TrimRight(s, "\r\n")
	for _, l := range r.literals {
		s = strings.ReplaceAll(s, l, redacted)
	}
	s = reKeyHdr.ReplaceAllString(s, redacted)
	s = reBearer.ReplaceAllString(s, "Bearer "+redacted)
	s = reKV.ReplaceAllString(s, "${1}${2}"+redacted)
	s = rePrefix.ReplaceAllString(s, redacted)
	s = reLongTok.ReplaceAllStringFunc(s, func(m string) string {
		// Long opaque runs (tokens, keys, hashes) are redacted; plain paths
		// (several slashes) and all-letter words are left readable.
		var digit, letter bool
		for _, c := range m {
			switch {
			case c >= '0' && c <= '9':
				digit = true
			case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
				letter = true
			}
		}
		if digit && letter && strings.Count(m, "/") < 2 {
			return redacted
		}
		return m
	})
	if rs := []rune(s); len(rs) > maxLogLine {
		s = string(rs[:maxLogLine]) + "..."
	}
	return s
}
