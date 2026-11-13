package llm

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// AutoModel is the model name a client sends to let the hub choose the model
// for each message from the user's own keys.
const AutoModel = "auto"

// Tier is a rough capability class of a model, judged from its name.
type Tier int

const (
	// TierUnusable models cannot chat (embeddings, speech, image generation...).
	TierUnusable Tier = iota
	// TierTiny models are small and cheap (nano, lite, 8b...): last resort.
	TierTiny
	// TierFast models are quick, capable small models (flash, mini, haiku).
	TierFast
	// TierStrong is the default for models we do not recognise.
	TierStrong
	// TierFrontier models are the best available (opus, gpt-5, gemini pro...).
	TierFrontier
)

func (t Tier) String() string {
	switch t {
	case TierUnusable:
		return "unusable"
	case TierTiny:
		return "tiny"
	case TierFast:
		return "fast"
	case TierFrontier:
		return "frontier"
	}
	return "strong"
}

// Candidate is one model the Auto router may choose: a model reachable with
// one of the user's keys.
type Candidate struct {
	SecretID string
	Provider string
	Model    string
	// Vision reports that the model accepts images (see VisionCapable).
	Vision bool
}

// NewCandidate builds a Candidate with Vision filled in from the model name.
func NewCandidate(secretID, provider, model string) Candidate {
	return Candidate{SecretID: secretID, Provider: provider, Model: model, Vision: VisionCapable(model)}
}

// AutoRequest describes the message the Auto router picks a model for.
type AutoRequest struct {
	Text   string
	Images bool   // images are attached
	Mode   string // fast | deep | team
}

// Complex reports whether the request deserves the best model: Deep or Team
// mode, a long message, code, or a request to build, write or analyse
// something substantial. Everything else is a short chat.
func (r AutoRequest) Complex() bool {
	switch strings.ToLower(r.Mode) {
	case "deep", "team":
		return true
	}
	if utf8.RuneCountInString(r.Text) > 400 || strings.Contains(r.Text, "```") {
		return true
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(r.Text), notAlnum) {
		if w == "app" || w == "apps" || w == "application" || w == "applications" {
			return true
		}
		for _, k := range complexWords {
			if strings.HasPrefix(w, k) {
				return true
			}
		}
	}
	return false
}

// complexWords are word prefixes that mark a substantial task.
var complexWords = []string{
	"build", "code", "coding", "page", "website", "webpage", "site", "landing", "document", "report",
	"analy", "slide", "deck", "presentation", "design", "implement", "program", "script",
	"debug", "refactor", "essay", "spreadsheet", "dashboard", "research",
}

func notAlnum(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
}

// modelTokens lowercases the model id, drops any "vendor/" prefix and
// ":variant" suffix (OpenRouter style), and splits it into alphanumeric words.
func modelTokens(model string) (string, []string) {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if i := strings.Index(m, ":"); i >= 0 {
		m = m[:i]
	}
	return m, strings.FieldsFunc(m, func(r rune) bool { return notAlnum(r) && r != '.' })
}

var (
	dateRe    = regexp.MustCompile(`\d{4}-\d{2}-\d{2}|\d{8}|\d{6}`)
	versionRe = regexp.MustCompile(`(\d+)(?:[.\-](\d{1,2}))?(?:\D|$)`)
	sizeRe    = regexp.MustCompile(`^(\d+(?:\.\d+)?)b$`)
)

// modelVersion extracts the family version from a model id ("claude-opus-4-1"
// → 4.1, "gpt-5.5" → 5.5, "gemini-2.5-pro" → 2.5), ignoring dates. 0 when none.
func modelVersion(model string) float64 {
	m, _ := modelTokens(model)
	m = dateRe.ReplaceAllString(m, "")
	for _, sm := range versionRe.FindAllStringSubmatch(m, -1) {
		major, err := strconv.Atoi(sm[1])
		if err != nil || major >= 100 {
			continue
		}
		v := float64(major)
		if sm[2] != "" {
			minor, _ := strconv.Atoi(sm[2])
			if len(sm[2]) == 1 {
				v += float64(minor) / 10
			} else {
				v += float64(minor) / 100
			}
		}
		return v
	}
	return 0
}

// unusableWords mark models that are not chat models.
var unusableWords = map[string]bool{
	"embed": true, "embedding": true, "embeddings": true, "whisper": true, "tts": true, "dall": true,
	"dalle": true, "davinci": true, "babbage": true, "moderation": true, "realtime": true,
	"transcribe": true, "audio": true, "image": true, "imagen": true, "rerank": true, "guard": true,
	"veo": true, "sora": true, "lyria": true, "aqa": true, "search": true, "computer": true,
}

var (
	fastWords = map[string]bool{"flash": true, "mini": true, "haiku": true, "turbo": true, "instant": true, "fast": true, "air": true}
	tinyWords = map[string]bool{"nano": true, "lite": true, "small": true, "tiny": true, "micro": true}
)

// ModelTier classifies a model by name. Unknown chat models are TierStrong.
func ModelTier(model string) Tier {
	_, toks := modelTokens(model)
	if len(toks) == 0 {
		return TierUnusable
	}
	has := func(w string) bool {
		for _, t := range toks {
			if t == w {
				return true
			}
		}
		return false
	}
	for _, t := range toks {
		for _, p := range strings.Split(t, ".") {
			if unusableWords[p] || strings.HasPrefix(p, "embed") || strings.HasPrefix(p, "dall") {
				return TierUnusable
			}
		}
	}
	tiny, fast := false, false
	for _, t := range toks {
		if tinyWords[t] {
			tiny = true
		}
		if fastWords[t] {
			fast = true
		}
		if sm := sizeRe.FindStringSubmatch(t); sm != nil {
			if n, err := strconv.ParseFloat(sm[1], 64); err == nil {
				switch {
				case n <= 14:
					tiny = true
				case n <= 35:
					fast = true
				}
			}
		}
	}
	if tiny {
		return TierTiny
	}
	if fast {
		return TierFast
	}
	v := modelVersion(model)
	first := toks[0]
	switch {
	case has("opus"):
		if v == 0 || v >= 4 {
			return TierFrontier
		}
	case has("sonnet"):
		if v >= 5 {
			return TierFrontier
		}
	case first == "gpt" || strings.HasPrefix(first, "gpt"):
		if v >= 5 && !has("oss") {
			return TierFrontier
		}
	case first == "o3" || first == "o4" || first == "o5":
		return TierFrontier
	case strings.HasPrefix(first, "gemini"):
		if (has("pro") || has("ultra")) && (v == 0 || v >= 2.5) {
			return TierFrontier
		}
	case strings.HasPrefix(first, "grok"):
		if v >= 4 {
			return TierFrontier
		}
	case strings.HasPrefix(first, "kimi"):
		for _, t := range toks {
			if len(t) > 1 && t[0] == 'k' && t[1] >= '2' && t[1] <= '9' {
				return TierFrontier
			}
		}
	case strings.HasPrefix(first, "qwen"):
		if has("max") {
			return TierFrontier
		}
	case strings.HasPrefix(first, "deepseek"):
		for _, t := range toks {
			if t == "reasoner" || (len(t) > 1 && t[0] == 'r' && t[1] >= '1' && t[1] <= '9') {
				return TierFrontier
			}
			if len(t) > 1 && t[0] == 'v' {
				if n, err := strconv.ParseFloat(t[1:], 64); err == nil && n >= 4 {
					return TierFrontier
				}
			}
		}
	}
	return TierStrong
}

// VisionCapable reports whether the model is known to accept images. Unknown
// models report false (they may still work; the agent copes with a refusal).
func VisionCapable(model string) bool {
	if ModelTier(model) == TierUnusable {
		return false
	}
	_, toks := modelTokens(model)
	has := func(w string) bool {
		for _, t := range toks {
			if t == w {
				return true
			}
		}
		return false
	}
	for _, t := range toks {
		switch t {
		case "vision", "vl", "llava", "pixtral", "qvq", "omni", "maverick", "scout":
			return true
		}
		if strings.HasSuffix(t, "vl") && strings.HasPrefix(t, "qwen") {
			return true
		}
	}
	v := modelVersion(model)
	first := toks[0]
	switch {
	case first == "claude" || has("opus") || has("sonnet") || has("haiku"):
		return v == 0 || v >= 3
	case strings.HasPrefix(first, "gemini"):
		return true
	case first == "chatgpt":
		return true
	case first == "gpt" || strings.HasPrefix(first, "gpt"):
		if has("oss") {
			return false
		}
		if has("4o") || (len(toks) > 1 && strings.HasPrefix(toks[1], "4o")) {
			return true
		}
		return v >= 4.1 || (v == 4 && has("turbo"))
	case first == "o1" || first == "o3":
		return !has("mini") && !has("preview")
	case first == "o4" || first == "o5":
		return true
	case strings.HasPrefix(first, "grok"):
		return v >= 4
	case strings.HasPrefix(first, "llama"):
		return v >= 4 || (v >= 3.2 && (has("11b") || has("90b")))
	case strings.HasPrefix(first, "kimi"):
		return v >= 2.5
	}
	return false
}

// PickAuto orders the usable candidates best-first for the request:
//   - images attached: models that can see images first;
//   - complex requests (see AutoRequest.Complex): frontier, then strong, fast, tiny;
//   - short chat: a fast (not tiny) model when there is one, otherwise the best.
//
// Within a tier, models of the user's earlier keys come first, then higher
// versions, then shorter ids (aliases before dated snapshots). Unusable models
// (embeddings, speech...) and duplicates are dropped.
func PickAuto(models []Candidate, req AutoRequest) []Candidate {
	type item struct {
		c    Candidate
		tier Tier
		ver  float64
		key  int
		idx  int
	}
	keyIdx := map[string]int{}
	seen := map[string]bool{}
	var items []item
	for i, c := range models {
		c.Model = strings.TrimSpace(c.Model)
		if c.Model == "" || strings.EqualFold(c.Model, AutoModel) {
			continue
		}
		dk := c.SecretID + "\x00" + c.Model
		if seen[dk] {
			continue
		}
		seen[dk] = true
		t := ModelTier(c.Model)
		if t == TierUnusable {
			continue
		}
		if _, ok := keyIdx[c.SecretID]; !ok {
			keyIdx[c.SecretID] = len(keyIdx)
		}
		items = append(items, item{c: c, tier: t, ver: modelVersion(c.Model), key: keyIdx[c.SecretID], idx: i})
	}
	complex := req.Complex()
	if complex {
		// Free tiers and the openrouter/auto meta-model are the usual sources of
		// empty or truncated replies on big tasks; skip them while anything else is left.
		kept := items[:0:0]
		for _, it := range items {
			m := strings.ToLower(it.c.Model)
			if strings.HasSuffix(m, ":free") || m == "openrouter/auto" || strings.HasSuffix(m, "/auto") {
				continue
			}
			kept = append(kept, it)
		}
		if len(kept) > 0 {
			items = kept
		}
	}
	rank := func(t Tier) int {
		if complex {
			return int(TierFrontier - t) // frontier 0, strong 1, fast 2, tiny 3
		}
		switch t {
		case TierFast:
			return 0
		case TierFrontier:
			return 1
		case TierStrong:
			return 2
		}
		return 3
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if req.Images && a.c.Vision != b.c.Vision {
			return a.c.Vision
		}
		if ra, rb := rank(a.tier), rank(b.tier); ra != rb {
			return ra < rb
		}
		if !complex {
			// Short chat: a thinking model burns its budget on reasoning; prefer plain ones.
			if ta, tb := isThinkingName(a.c.Model), isThinkingName(b.c.Model); ta != tb {
				return tb
			}
		}
		if a.key != b.key {
			return a.key < b.key
		}
		if a.ver != b.ver {
			return a.ver > b.ver
		}
		if len(a.c.Model) != len(b.c.Model) {
			return len(a.c.Model) < len(b.c.Model)
		}
		return a.idx < b.idx
	})
	out := make([]Candidate, len(items))
	for i, it := range items {
		out[i] = it.c
	}
	return out
}

// FallbackChain picks up to max fallbacks for ordered[0] from the rest of the
// best-first list, preferring models on keys not used yet (a different key
// survives an outage or quota limit of the first), then the next best.
func FallbackChain(ordered []Candidate, max int) []Candidate {
	if len(ordered) < 2 || max <= 0 {
		return nil
	}
	used := map[string]bool{ordered[0].SecretID: true}
	taken := make([]bool, len(ordered))
	var out []Candidate
	for i := 1; i < len(ordered) && len(out) < max; i++ {
		if !used[ordered[i].SecretID] {
			used[ordered[i].SecretID] = true
			taken[i] = true
			out = append(out, ordered[i])
		}
	}
	for i := 1; i < len(ordered) && len(out) < max; i++ {
		if !taken[i] {
			out = append(out, ordered[i])
		}
	}
	return out
}

// isThinkingName reports a model whose name marks it as a thinking variant.
func isThinkingName(model string) bool {
	return strings.Contains(strings.ToLower(model), "thinking")
}
