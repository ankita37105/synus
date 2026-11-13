package skills

import (
	"strings"
	"unicode"
)

// Hint thresholds: a hit must score at least minHintScore and at least
// hintRatio of the best hit to be worth suggesting.
const (
	minHintScore = 4.0
	hintRatio    = 0.5
	hintDescMax  = 200
)

// hintNoise are words that carry no topic; they are dropped from the hint query
// (find_skills still sees them) so "make slides" does not pull in every skill
// that says "make".
var hintNoise = map[string]bool{
	"make": true, "create": true, "build": true, "generate": true, "quick": true, "quickly": true, "simple": true,
	"what": true, "how": true, "why": true, "who": true, "when": true, "where": true, "which": true,
	"hi": true, "hello": true, "hey": true, "thanks": true, "thank": true, "just": true, "get": true, "give": true,
	"tell": true, "about": true, "our": true, "your": true, "like": true, "today": true, "there": true, "new": true,
}

// webWords mark a request for a web page, site or UI.
var webWords = map[string]bool{
	"website": true, "websites": true, "webpage": true, "webpages": true, "site": true, "sites": true,
	"html": true, "ui": true, "frontend": true, "homepage": true, "portfolio": true,
	"css": true, "webapp": true,
}

// Hints returns up to n skills relevant to query as "- name: description"
// lines, or "" when nothing scores well enough. Web page, site and UI requests
// always include frontend-design (and landing-page-copy for landing pages)
// when those skills exist.
func (ix *Index) Hints(query string, n int) string {
	if ix == nil || len(ix.skills) == 0 || n <= 0 {
		return ""
	}
	var picked []*Skill
	seen := map[string]bool{}
	add := func(s *Skill) {
		if s != nil && !seen[s.Name] && len(picked) < n {
			seen[s.Name] = true
			picked = append(picked, s)
		}
	}

	web, landing := webIntent(query)
	if web {
		// single-file-web-page is the cloud-ready recipe (one HTML file, no
		// shell); frontend-design adds the visual direction.
		for _, name := range []string{"single-file-web-page", "frontend-design"} {
			if s, ok := ix.Get(name); ok {
				add(s)
			}
		}
	}
	if landing {
		if s, ok := ix.Get("landing-page-copy"); ok {
			add(s)
		}
	}
	hits := ix.Search(hintQuery(query), n+len(picked))
	if len(hits) > 0 {
		floor := hits[0].Score * hintRatio
		if floor < minHintScore {
			floor = minHintScore
		}
		for _, h := range hits {
			if h.Score >= floor {
				add(h.Skill)
			}
		}
	}
	if len(picked) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, s := range picked {
		sb.WriteString("- ")
		sb.WriteString(s.Name)
		if d := oneLine(s.Description, hintDescMax); d != "" {
			sb.WriteString(": ")
			sb.WriteString(d)
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

// webIntent reports whether query asks for a web page/site/UI, and whether it
// is a landing page.
func webIntent(query string) (web, landing bool) {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		next := ""
		if i+1 < len(words) {
			next = words[i+1]
		}
		switch {
		case w == "landing" && (next == "page" || next == "pages"):
			web, landing = true, true
		case webWords[w]:
			web = true
		case w == "web" && (next == "page" || next == "pages" || next == "site" || next == "app"):
			web = true
		}
	}
	return web, landing
}

// hintQuery drops topic-free words; if nothing is left there is nothing to hint.
func hintQuery(query string) string {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	kept := words[:0]
	for _, w := range words {
		if !hintNoise[w] && !stop[stem(w)] {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " ")
}
