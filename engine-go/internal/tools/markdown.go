package tools

import (
	"regexp"
	"strings"
)

// A tiny Markdown model shared by the docx, pdf and html writers: headings,
// paragraphs, bullet/numbered lists, tables, code blocks, rules; inline bold,
// italic, code and links.

type blockKind int

const (
	bParagraph blockKind = iota
	bHeading
	bBullet
	bNumbered
	bTable
	bCode
	bRule
	bQuote
)

// Run is a styled piece of inline text.
type Run struct {
	Text   string
	Bold   bool
	Italic bool
	Code   bool
}

type block struct {
	kind   blockKind
	level  int   // heading level 1-6; list nesting depth
	runs   []Run // paragraph, heading, list item, quote
	cells  [][][]Run
	code   string
	number int // numbered list: item number
	list   int // numbered list: list instance (restart numbering)
}

var (
	reHeading  = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	reBullet   = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	reNumbered = regexp.MustCompile(`^(\s*)(\d{1,9})[.)]\s+(.*)$`)
	reTableSep = regexp.MustCompile(`^\s*\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)*\|?\s*$`)
)

func isTableRow(l string) bool { return strings.Contains(l, "|") && strings.TrimSpace(l) != "" }

func splitRow(l string) []string {
	l = strings.TrimSpace(l)
	l = strings.TrimPrefix(l, "|")
	l = strings.TrimSuffix(l, "|")
	var cells []string
	var cur strings.Builder
	esc := false
	for _, r := range l {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\':
			esc = true
		case r == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

// parseMarkdown turns Markdown text into blocks.
func parseMarkdown(src string) []block {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(src, "\n")
	var out []block
	var para []string
	listID := 0
	inNumbered := false
	flush := func() {
		if len(para) > 0 {
			out = append(out, block{kind: bParagraph, runs: parseInline(strings.Join(para, " "))})
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		trim := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~"):
			flush()
			fence := trim[:3]
			var code []string
			i++
			for ; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), fence); i++ {
				code = append(code, lines[i])
			}
			out = append(out, block{kind: bCode, code: strings.Join(code, "\n")})
			inNumbered = false
		case trim == "":
			flush()
		case isRule(l):
			flush()
			out = append(out, block{kind: bRule})
			inNumbered = false
		case reHeading.MatchString(trim):
			flush()
			m := reHeading.FindStringSubmatch(trim)
			out = append(out, block{kind: bHeading, level: len(m[1]), runs: parseInline(m[2])})
			inNumbered = false
		case isTableRow(l) && i+1 < len(lines) && reTableSep.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-"):
			flush()
			hdr := splitRow(l)
			b := block{kind: bTable}
			b.cells = append(b.cells, inlineCells(hdr, len(hdr)))
			i += 2
			for ; i < len(lines) && isTableRow(lines[i]); i++ {
				b.cells = append(b.cells, inlineCells(splitRow(lines[i]), len(hdr)))
			}
			i--
			out = append(out, b)
			inNumbered = false
		case reBullet.MatchString(l):
			flush()
			m := reBullet.FindStringSubmatch(l)
			out = append(out, block{kind: bBullet, level: indentLevel(m[1]), runs: parseInline(m[2])})
			inNumbered = false
		case reNumbered.MatchString(l):
			flush()
			m := reNumbered.FindStringSubmatch(l)
			if !inNumbered {
				listID++
				inNumbered = true
			}
			n := 0
			for _, c := range m[2] {
				n = n*10 + int(c-'0')
			}
			out = append(out, block{kind: bNumbered, level: indentLevel(m[1]), runs: parseInline(m[3]), number: n, list: listID})
		case strings.HasPrefix(trim, ">"):
			flush()
			out = append(out, block{kind: bQuote, runs: parseInline(strings.TrimSpace(strings.TrimLeft(trim, "> ")))})
			inNumbered = false
		default:
			// A continuation line of a list item stays with the item.
			if n := len(out); n > 0 && para == nil && (out[n-1].kind == bBullet || out[n-1].kind == bNumbered) &&
				(strings.HasPrefix(l, "  ") || strings.HasPrefix(l, "\t")) {
				out[n-1].runs = append(out[n-1].runs, Run{Text: " "})
				out[n-1].runs = append(out[n-1].runs, parseInline(trim)...)
				continue
			}
			para = append(para, trim)
			inNumbered = false
		}
	}
	flush()
	return out
}

func inlineCells(cells []string, n int) [][]Run {
	out := make([][]Run, n)
	for i := 0; i < n; i++ {
		if i < len(cells) {
			out[i] = parseInline(cells[i])
		}
	}
	return out
}

func indentLevel(ws string) int {
	ws = strings.ReplaceAll(ws, "\t", "    ")
	lv := len(ws) / 2
	if lv > 4 {
		lv = 4
	}
	return lv
}

var reLink = regexp.MustCompile(`\[([^\]]*)\]\(([^)\s]*)[^)]*\)`)

// parseInline handles **bold**, __bold__, *italic*, _italic_, `code` and
// [text](url) (rendered as "text (url)").
func parseInline(s string) []Run {
	s = reLink.ReplaceAllStringFunc(s, func(m string) string {
		p := reLink.FindStringSubmatch(m)
		if p[1] == "" || p[1] == p[2] {
			return p[2]
		}
		return p[1] + " (" + p[2] + ")"
	})
	var runs []Run
	var cur strings.Builder
	bold, italic := false, false
	flush := func() {
		if cur.Len() > 0 {
			runs = append(runs, Run{Text: cur.String(), Bold: bold, Italic: italic})
			cur.Reset()
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\' && i+1 < len(rs) && strings.ContainsRune("\\`*_{}[]()#+-.!|>~", rs[i+1]):
			cur.WriteRune(rs[i+1])
			i++
		case c == '`':
			j := i + 1
			for j < len(rs) && rs[j] != '`' {
				j++
			}
			if j < len(rs) {
				flush()
				runs = append(runs, Run{Text: string(rs[i+1 : j]), Code: true, Bold: bold, Italic: italic})
				i = j
			} else {
				cur.WriteRune(c)
			}
		case (c == '*' || c == '_') && i+1 < len(rs) && rs[i+1] == c:
			if c == '_' && !wordBoundary(rs, i) {
				cur.WriteRune(c)
				continue
			}
			flush()
			bold = !bold
			i++
		case c == '*' || (c == '_' && wordBoundary(rs, i)):
			flush()
			italic = !italic
		case c == '~' && i+1 < len(rs) && rs[i+1] == '~':
			i++ // strikethrough markers are dropped
		default:
			cur.WriteRune(c)
		}
	}
	flush()
	return runs
}

// wordBoundary reports whether the underscore at i is an emphasis marker
// rather than part of a word such as snake_case.
func wordBoundary(rs []rune, i int) bool {
	isWord := func(r rune) bool {
		return r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127
	}
	prev := i == 0 || !isWord(rs[i-1])
	j := i + 1
	for j < len(rs) && rs[j] == '_' {
		j++
	}
	next := j >= len(rs) || !isWord(rs[j])
	return prev || next
}

func plain(runs []Run) string {
	var sb strings.Builder
	for _, r := range runs {
		sb.WriteString(r.Text)
	}
	return sb.String()
}

// isRule reports whether the line is a thematic break (---, ***, ___).
func isRule(l string) bool {
	t := strings.ReplaceAll(strings.TrimSpace(l), " ", "")
	if len(t) < 3 || (t[0] != '-' && t[0] != '*' && t[0] != '_') {
		return false
	}
	return strings.Trim(t, string(t[0])) == ""
}
