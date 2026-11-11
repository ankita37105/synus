package skills

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// Field weights: a match in the name counts more than one in the description.
const (
	wName = 4.0
	wTags = 2.5
	wCat  = 1.0
	wDesc = 1.0
)

var stop = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "of": true, "to": true, "for": true,
	"in": true, "on": true, "with": true, "my": true, "me": true, "i": true, "is": true, "it": true,
	"this": true, "that": true, "some": true, "please": true, "can": true, "you": true, "do": true,
	"make": true, "write": true, "create": true, "help": true, "need": true, "want": true,
}

// tokens lower-cases, splits on non-alphanumerics and lightly stems.
func tokens(s string) []string {
	f := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	out := f[:0]
	for _, w := range f {
		if len(w) < 2 {
			continue
		}
		out = append(out, stem(w))
	}
	return out
}

func stem(w string) string {
	n := len(w)
	switch {
	case n > 4 && strings.HasSuffix(w, "ies"):
		return w[:n-3] + "y"
	case n > 5 && strings.HasSuffix(w, "sses"):
		return w[:n-2]
	case n > 4 && strings.HasSuffix(w, "es") && strings.ContainsRune("xz", rune(w[n-3])):
		return w[:n-2]
	case n > 5 && (strings.HasSuffix(w, "ches") || strings.HasSuffix(w, "shes")):
		return w[:n-2]
	case n > 6 && strings.HasSuffix(w, "ing"):
		return w[:n-3]
	case n > 5 && strings.HasSuffix(w, "ed"):
		return w[:n-2]
	case n > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is"):
		return w[:n-1]
	}
	return w
}

func (ix *Index) finish() {
	var total float64
	for _, s := range ix.skills {
		s.tf = map[string]float64{}
		add := func(text string, w float64) {
			for _, t := range tokens(text) {
				s.tf[t] += w
				s.len += w
			}
		}
		add(s.Name, wName)
		add(strings.Join(s.Tags, " "), wTags)
		add(s.Category, wCat)
		add(s.Description, wDesc)
		for t := range s.tf {
			ix.df[t]++
		}
		total += s.len
	}
	if len(ix.skills) > 0 {
		ix.avgLen = total / float64(len(ix.skills))
	}
}

// Hit is a ranked search result.
type Hit struct {
	Skill *Skill
	Score float64
}

// Search ranks skills against query with BM25 (weighted fields) and returns at
// most limit hits; stop words are ignored and a query of only stop words falls
// back to all its tokens.
func (ix *Index) Search(query string, limit int) []Hit {
	if ix == nil || len(ix.skills) == 0 {
		return nil
	}
	if limit <= 0 || limit > MaxResults {
		limit = MaxResults
	}
	var q []string
	all := tokens(query)
	for _, t := range all {
		if !stop[t] {
			q = append(q, t)
		}
	}
	if len(q) == 0 {
		q = all
	}
	if len(q) == 0 {
		return nil
	}
	const k1, b = 1.4, 0.6
	n := float64(len(ix.skills))
	var hits []Hit
	for _, s := range ix.skills {
		var score float64
		for _, t := range q {
			f := s.tf[t]
			if f == 0 {
				continue
			}
			df := float64(ix.df[t])
			idf := math.Log(1 + (n-df+0.5)/(df+0.5))
			score += idf * f * (k1 + 1) / (f + k1*(1-b+b*s.len/ix.avgLen))
		}
		if score > 0 {
			hits = append(hits, Hit{Skill: s, Score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Skill.Name < hits[j].Skill.Name
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}
