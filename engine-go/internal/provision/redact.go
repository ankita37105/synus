package provision

import (
	"bytes"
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
	literals [][]byte // private copies; Wipe zeroes them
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
func (r *Redactor) Add(lit string) { r.AddBytes([]byte(lit)) }

// AddBytes registers a literal secret given as bytes. The redactor keeps its
// own copy (so the caller can zero the original) and never makes a string of
// it; Wipe zeroes the copy.
func (r *Redactor) AddBytes(lit []byte) {
	lit = bytes.TrimSpace(lit)
	if len(lit) < 4 {
		return
	}
	cp := append([]byte(nil), lit...)
	r.literals = append(r.literals, cp)
	// Multi-line literals (PEM keys): redact each long line individually too
	// (sub-slices of the same copy, so Wipe covers them).
	if bytes.IndexByte(cp, 10) >= 0 {
		for _, ln := range bytes.Split(cp, []byte{10}) {
			if ln = bytes.TrimSpace(ln); len(ln) >= 4 {
				r.literals = append(r.literals, ln)
			}
		}
	}
}

// Wipe zeroes every literal the redactor holds; afterwards it only applies the
// pattern based rules.
func (r *Redactor) Wipe() {
	for _, l := range r.literals {
		for i := range l {
			l[i] = 0
		}
	}
	r.literals = nil
}

// Line redacts one line of output and bounds its length.
func (r *Redactor) Line(s string) string {
	s = strings.TrimRight(s, "\r\n")
	if len(r.literals) > 0 {
		b := []byte(s)
		for _, l := range r.literals {
			b = bytes.ReplaceAll(b, l, []byte(redacted))
		}
		s = string(b)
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
