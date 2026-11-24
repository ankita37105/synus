package templates

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

// The secret scanner. A template must never carry secrets or personal data.
// Scan redacts everything it finds in place and reports it:
//
//   - Hard findings (API keys, tokens, private keys, JWTs, credentials in
//     URLs, webhook URLs) make an EXPORT fail: the user fixes the bot first.
//     On IMPORT they are redacted and reported, never kept.
//   - Soft findings are personal data that is stripped and listed back:
//     email addresses and phone numbers (a memory that has one is dropped
//     whole; in other text they are redacted), vault references, IP
//     addresses and the user's own server ids and names.
//
// Chat history, files and file memories are never exported in the first
// place (export only reads instructions, playbook memories and routines).

// Finding is one thing the scanner found. Field names the place
// ("instructions", "memories[2]", "routines[0].prompt", ...).
type Finding struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
	Hard   bool   `json:"hard,omitempty"`
}

// ScanOptions adds the user's own identifiers to look for.
type ScanOptions struct {
	// ServerIDs and ServerNames are the user's node ids and names; any
	// occurrence is redacted.
	ServerIDs   []string
	ServerNames []string
}

type pattern struct {
	re     *regexp.Regexp
	reason string
	hard   bool
	repl   string
	// ok, when set, must accept the match (filters false positives).
	ok func(string) bool
}

var hardPatterns = []pattern{
	{regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`), "private key", true, "[secret removed]", nil},
	{regexp.MustCompile(`\bsk-(?:ant-|proj-|or-)?[A-Za-z0-9_\-]{16,}`), "API key", true, "[secret removed]", nil},
	{regexp.MustCompile(`\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{10,}`), "payment API key", true, "[secret removed]", nil},
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), "GitHub token", true, "[secret removed]", nil},
	{regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{16,}`), "GitLab token", true, "[secret removed]", nil},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "AWS access key", true, "[secret removed]", nil},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{30,}`), "Google API key", true, "[secret removed]", nil},
	{regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9\-]{10,}`), "Slack token", true, "[secret removed]", nil},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`), "access token (JWT)", true, "[secret removed]", nil},
	{regexp.MustCompile(`(?i)\bhttps?://(?:hooks\.slack\.com/services|(?:canary\.|ptb\.)?discord(?:app)?\.com/api/webhooks|[^\s/]+/hooks)/[^\s"'<>)]+`), "webhook URL", true, "[webhook removed]", nil},
	{regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^\s/:@"']+:[^\s/@"']+@[^\s"']+`), "password in a URL", true, "[secret removed]", nil},
	{regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>]*[?&](?:token|access_token|api_key|apikey|key|secret|sig|signature|password)=[^\s&"'<>]{6,}[^\s"'<>]*`), "URL with a token", true, "[secret removed]", nil},
	{regexp.MustCompile(`(?i)\b(?:api[_ -]?key|secret|token|password|passwd|bearer|auth[_ -]?token|client[_ -]?secret)\b["']?\s*[:=]\s*["']?[A-Za-z0-9_\-+/.=]{8,}`), "a password or key", true, "[secret removed]", keyValue},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9_\-.=]{16,}`), "bearer token", true, "[secret removed]", nil},
}

var (
	vaultRe = regexp.MustCompile(`\{\{\s*vault\s*:[^}]*\}\}`)
	emailRe = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9\-]+(?:\.[a-z0-9\-]+)*\.[a-z]{2,}\b`)
	phoneRe = regexp.MustCompile(`(?:\+\d{1,3}[\s.\-]?)?(?:\(\d{2,4}\)[\s.\-]?)?\d{2,4}[\s.\-]\d{3,4}(?:[\s.\-]?\d{2,4})?\b|\+\d{9,14}\b`)
	ipv4Re  = regexp.MustCompile(`\b(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}\b`)
	tokenRe = regexp.MustCompile(`[A-Za-z0-9+/_\-]{32,}={0,2}`)
)

// keyValue accepts "password: X" only when X looks like a value rather
// than a word ("password: required" is fine, "password: hunter22" is not).
func keyValue(m string) bool {
	i := strings.IndexAny(m, ":=")
	v := strings.Trim(m[i+1:], " \t\"'")
	return digits(v) > 0 || len(v) >= 20
}

func digits(s string) int {
	n := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			n++
		}
	}
	return n
}

// entropy is the Shannon entropy in bits per character.
func entropy(s string) float64 {
	if s == "" {
		return 0
	}
	freq := map[rune]float64{}
	for _, r := range s {
		freq[r]++
	}
	n := float64(len([]rune(s)))
	var h float64
	for _, c := range freq {
		p := c / n
		h -= p * math.Log2(p)
	}
	return h
}

// looksLikeToken flags long random strings (mixed letters and digits, high
// entropy) that no pattern above knows.
func looksLikeToken(s string) bool {
	if strings.Count(s, "-") > 4 || strings.Count(s, "/") > 2 {
		return false // a long slug or a path
	}
	d := digits(s)
	letters := 0
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			letters++
		}
	}
	return d >= 4 && letters >= 8 && entropy(s) >= 4.0
}

type scanner struct {
	opt      ScanOptions
	findings []Finding
}

func (sc *scanner) add(field, reason string, hard bool) {
	for _, f := range sc.findings {
		if f.Field == field && f.Reason == reason {
			return
		}
	}
	sc.findings = append(sc.findings, Finding{Field: field, Reason: reason, Hard: hard})
}

// secrets redacts hard secrets in s.
func (sc *scanner) secrets(field, s string) string {
	for _, p := range hardPatterns {
		s = p.re.ReplaceAllStringFunc(s, func(m string) string {
			if p.ok != nil && !p.ok(m) {
				return m
			}
			sc.add(field, p.reason, true)
			return p.repl
		})
	}
	s = tokenRe.ReplaceAllStringFunc(s, func(t string) string {
		if looksLikeToken(t) {
			sc.add(field, "a long random string that looks like a key", true)
			return "[secret removed]"
		}
		return t
	})
	return s
}

// personal redacts personal data in s and reports whether any was found.
func (sc *scanner) personal(field, s string) (string, bool) {
	hit := false
	rep := func(re *regexp.Regexp, reason, repl string, ok func(string) bool) {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			if ok != nil && !ok(m) {
				return m
			}
			hit = true
			sc.add(field, reason, false)
			return repl
		})
	}
	rep(vaultRe, "vault reference", "[vault reference removed]", nil)
	rep(emailRe, "email address", "[email removed]", nil)
	rep(phoneRe, "phone number", "[phone removed]", func(m string) bool { return digits(m) >= 9 })
	rep(ipv4Re, "IP address", "[address removed]", func(m string) bool {
		return !strings.HasPrefix(m, "0.") && m != "127.0.0.1"
	})
	for _, id := range sc.opt.ServerIDs {
		if id = strings.TrimSpace(id); len(id) >= 6 && strings.Contains(s, id) {
			hit = true
			sc.add(field, "server id", false)
			s = strings.ReplaceAll(s, id, "[server removed]")
		}
	}
	for _, n := range sc.opt.ServerNames {
		n = strings.TrimSpace(n)
		if len(n) < 4 {
			continue
		}
		re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(n) + `\b`)
		if re.MatchString(s) {
			hit = true
			sc.add(field, "server name", false)
			s = re.ReplaceAllString(s, "[server removed]")
		}
	}
	return s, hit
}

func (sc *scanner) text(field, s string) string {
	s = sc.secrets(field, s)
	s, _ = sc.personal(field, s)
	return s
}

// Scan cleans m in place and returns what it found (hard findings first is
// not guaranteed; use HasHard).
func Scan(m *Manifest, opt ScanOptions) []Finding {
	sc := &scanner{opt: opt}
	m.Name = sc.secrets("name", m.Name)
	m.Label = sc.secrets("label", m.Label)
	m.Description = sc.text("description", m.Description)
	m.Author = sc.text("author", m.Author)
	m.Instructions = sc.text("instructions", m.Instructions)
	mems := m.Memories[:0:0]
	for i, x := range m.Memories {
		field := fmt.Sprintf("memories[%d]", i)
		before := len(sc.findings)
		t := sc.secrets(field, x.Text)
		if len(sc.findings) > before {
			continue // a memory that held a secret is dropped whole
		}
		if _, hit := sc.personal(field, t); hit {
			// Personal memories are left out entirely: a playbook memory
			// with a name, address or number in it is not a playbook.
			for j := range sc.findings {
				if sc.findings[j].Field == field {
					sc.findings[j].Reason += " (memory left out)"
				}
			}
			continue
		}
		x.Text = t
		mems = append(mems, x)
	}
	m.Memories = mems
	for i := range m.Routines {
		m.Routines[i].Name = sc.secrets(fmt.Sprintf("routines[%d].name", i), m.Routines[i].Name)
		m.Routines[i].Prompt = sc.text(fmt.Sprintf("routines[%d].prompt", i), m.Routines[i].Prompt)
	}
	return sc.findings
}

// HasHard reports whether any finding is a hard secret.
func HasHard(fs []Finding) bool {
	for _, f := range fs {
		if f.Hard {
			return true
		}
	}
	return false
}

// OnlyHard returns the hard findings.
func OnlyHard(fs []Finding) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Hard {
			out = append(out, f)
		}
	}
	return out
}
