package tools

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// Rendered is a generated file ready to be stored.
type Rendered struct {
	Name string
	Mime string
	Data []byte
}

const (
	maxSheetRows = 50000
	maxSheetCols = 200
	maxCellRunes = 32000
)

var fileKinds = map[string]struct{ ext, mime string }{
	"docx": {".docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
	"pdf":  {".pdf", "application/pdf"},
	"xlsx": {".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
	"md":   {".md", "text/markdown; charset=utf-8"},
	"csv":  {".csv", "text/csv; charset=utf-8"},
	"txt":  {".txt", "text/plain; charset=utf-8"},
	"html": {".html", "text/html; charset=utf-8"},
	"pptx": {".pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
	"json": {".json", "application/json"},
	"yaml": {".yaml", "application/yaml"},
	"xml":  {".xml", "application/xml"},
	"svg":  {".svg", "image/svg+xml"},
}

const kindList = "docx, pptx, pdf, xlsx, md, csv, txt, html, json, yaml, xml or svg"

// RenderFile builds a file of the given kind. content is Markdown for
// docx/pdf/html/md (or a complete HTML document for html), rows (JSON array of arrays/objects, CSV, or a Markdown
// table) for xlsx/csv, and plain text for txt.
func RenderFile(kind, filename, content string) (Rendered, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	spec, ok := fileKinds[kind]
	if !ok {
		return Rendered{}, fmt.Errorf("unsupported kind %q (use %s)", kind, kindList)
	}
	if strings.TrimSpace(content) == "" {
		return Rendered{}, errors.New("content is empty")
	}
	name := cleanFilename(filename, spec.ext)
	title := strings.TrimSuffix(name, spec.ext)
	var data []byte
	var err error
	if fenced[kind] {
		content = stripFence(content, kind)
	}
	switch kind {
	case "docx":
		data, err = BuildDOCX(content, title)
	case "pdf":
		data, err = BuildPDF(content, title)
	case "xlsx":
		var rows [][]string
		if rows, err = ParseRows(content); err == nil {
			data, err = BuildXLSX(rows)
		}
	case "csv":
		var rows [][]string
		if rows, err = ParseRows(content); err == nil {
			data, err = BuildCSV(rows)
		}
	case "pptx":
		data, err = BuildPPTX(content, title)
	case "json":
		data, err = buildJSON(content)
	case "xml":
		data, err = buildXML(content, "")
	case "svg":
		data, err = buildXML(content, "svg")
	case "yaml":
		data = []byte(strings.TrimSpace(strings.ToValidUTF8(strings.TrimPrefix(content, "\ufeff"), "\ufffd")) + "\n")
	case "html":
		if looksLikeHTML(content) {
			data = []byte(strings.TrimSpace(strings.ToValidUTF8(strings.TrimPrefix(strings.TrimSpace(content), "\ufeff"), "\ufffd")) + "\n")
		} else {
			data = []byte(BuildHTML(content, title))
		}
	case "md", "txt":
		data = []byte(strings.ToValidUTF8(content, "\ufffd"))
	}
	if err != nil {
		return Rendered{}, err
	}
	return Rendered{Name: name, Mime: spec.mime, Data: data}, nil
}

func cleanFilename(name, ext string) string {
	name = strings.TrimSpace(name)
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == "" {
		name = "document"
	}
	// Replace a wrong or missing extension.
	if cur := path.Ext(name); strings.EqualFold(cur, ext) {
		name = name[:len(name)-len(cur)]
	} else if _, known := knownExt[strings.ToLower(cur)]; known {
		name = name[:len(name)-len(cur)]
	}
	name = strings.Trim(strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`"<>:|?*`, r) {
			return '_'
		}
		return r
	}, name), ". ")
	if name == "" {
		name = "document"
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[:120])
	}
	return name + ext
}

var knownExt = map[string]struct{}{".docx": {}, ".pdf": {}, ".xlsx": {}, ".md": {}, ".csv": {}, ".txt": {}, ".html": {}, ".doc": {}, ".xls": {}, ".htm": {},
	".pptx": {}, ".ppt": {}, ".json": {}, ".yaml": {}, ".yml": {}, ".xml": {}, ".svg": {}, ".odt": {}, ".ods": {}, ".odp": {}, ".rtf": {}}

// ParseRows turns xlsx/csv content into a grid.
func ParseRows(content string) ([][]string, error) {
	c := strings.TrimSpace(content)
	var rows [][]string
	switch {
	case strings.HasPrefix(c, "["):
		var err error
		if rows, err = rowsFromJSON(c); err != nil {
			return nil, err
		}
	case hasMarkdownTable(c):
		for _, b := range parseMarkdown(c) {
			if b.kind == bTable {
				for _, r := range b.cells {
					row := make([]string, len(r))
					for i, cell := range r {
						row[i] = plain(cell)
					}
					rows = append(rows, row)
				}
				break
			}
		}
	default:
		cr := csv.NewReader(strings.NewReader(c))
		cr.Comma = guessDelimiter(c)
		cr.FieldsPerRecord = -1
		cr.LazyQuotes = true
		var err error
		if rows, err = cr.ReadAll(); err != nil {
			return nil, fmt.Errorf("could not read rows: %v", err)
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("no rows found")
	}
	if len(rows) > maxSheetRows {
		return nil, fmt.Errorf("too many rows (max %d)", maxSheetRows)
	}
	for i, r := range rows {
		if len(r) > maxSheetCols {
			return nil, fmt.Errorf("too many columns (max %d)", maxSheetCols)
		}
		for j, cell := range r {
			if rs := []rune(cell); len(rs) > maxCellRunes {
				rows[i][j] = string(rs[:maxCellRunes])
			}
		}
	}
	return rows, nil
}

func hasMarkdownTable(c string) bool {
	lines := strings.Split(c, "\n")
	for i := 0; i+1 < len(lines); i++ {
		if isTableRow(lines[i]) && reTableSep.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-") && strings.Contains(lines[i+1], "|") {
			return true
		}
	}
	return false
}

func guessDelimiter(c string) rune {
	first := c
	if i := strings.IndexByte(c, '\n'); i >= 0 {
		first = c[:i]
	}
	best, n := ',', strings.Count(first, ",")
	for _, d := range []rune{';', '\t', '|'} {
		if k := strings.Count(first, string(d)); k > n {
			best, n = d, k
		}
	}
	return best
}

func cellString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

func rowsFromJSON(c string) ([][]string, error) {
	dec := json.NewDecoder(strings.NewReader(c))
	dec.UseNumber()
	var items []json.RawMessage
	if err := dec.Decode(&items); err != nil {
		return nil, errors.New("rows must be a JSON array of arrays or objects")
	}
	var rows [][]string
	var keys []string
	for _, it := range items {
		it = bytes.TrimSpace(it)
		if len(it) == 0 {
			continue
		}
		switch it[0] {
		case '[':
			var cells []any
			d := json.NewDecoder(bytes.NewReader(it))
			d.UseNumber()
			if err := d.Decode(&cells); err != nil {
				return nil, errors.New("invalid row")
			}
			row := make([]string, len(cells))
			for i, v := range cells {
				row[i] = cellString(v)
			}
			rows = append(rows, row)
		case '{':
			ordered, vals, err := orderedObject(it)
			if err != nil {
				return nil, errors.New("invalid row object")
			}
			if keys == nil {
				keys = ordered
				rows = append(rows, append([]string(nil), keys...))
			}
			row := make([]string, len(keys))
			for i, k := range keys {
				row[i] = cellString(vals[k])
			}
			rows = append(rows, row)
		default:
			rows = append(rows, []string{cellString(strings.Trim(string(it), `"`))})
		}
	}
	return rows, nil
}

// orderedObject decodes a JSON object keeping key order.
func orderedObject(raw []byte) ([]string, map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, nil, errors.New("not an object")
	}
	var keys []string
	vals := map[string]any{}
	for d.More() {
		kt, err := d.Token()
		if err != nil {
			return nil, nil, err
		}
		k, _ := kt.(string)
		var v any
		if err := d.Decode(&v); err != nil {
			return nil, nil, err
		}
		keys = append(keys, k)
		vals[k] = v
	}
	return keys, vals, nil
}

// BuildCSV writes rows as CSV with a UTF-8 BOM (so Excel reads accents) and
// neutralises spreadsheet formula injection.
func BuildCSV(rows [][]string) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("\ufeff")
	w := csv.NewWriter(&buf)
	for _, r := range rows {
		out := make([]string, len(r))
		for i, c := range r {
			out[i] = neutraliseFormula(c)
		}
		if err := w.Write(out); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func neutraliseFormula(c string) string {
	if c == "" {
		return c
	}
	switch c[0] {
	case '=', '@', '+', '\t', '\r':
		return "'" + c
	case '-':
		if _, err := strconv.ParseFloat(c, 64); err != nil {
			return "'" + c
		}
	}
	return c
}

// BuildXLSX writes rows to a one-sheet workbook with a bold header row.
func BuildXLSX(rows [][]string) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()
	const sheet = "Sheet1"
	widths := map[int]int{}
	for ri, r := range rows {
		for ci, cell := range r {
			ref, err := excelize.CoordinatesToCellName(ci+1, ri+1)
			if err != nil {
				return nil, err
			}
			var v any = cell
			if n, ok := asNumber(cell); ok {
				v = n
			}
			if err := f.SetCellValue(sheet, ref, v); err != nil {
				return nil, err
			}
			if l := len([]rune(cell)); l > widths[ci] {
				widths[ci] = l
			}
		}
	}
	if len(rows) > 0 && len(rows[0]) > 0 {
		last, _ := excelize.CoordinatesToCellName(len(rows[0]), 1)
		if st, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}, Fill: excelize.Fill{Type: "pattern", Color: []string{"#E7E6E6"}, Pattern: 1}}); err == nil {
			_ = f.SetCellStyle(sheet, "A1", last, st)
		}
	}
	for ci, w := range widths {
		if w > 60 {
			w = 60
		}
		if w < 8 {
			w = 8
		}
		name, _ := excelize.ColumnNumberToName(ci + 1)
		_ = f.SetColWidth(sheet, name, name, float64(w)+2)
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// asNumber converts plain numeric strings (not identifiers with leading zeros).
func asNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 15 {
		return 0, false
	}
	t := strings.TrimLeft(s, "+-")
	if len(t) > 1 && t[0] == '0' && t[1] != '.' {
		return 0, false
	}
	if strings.ContainsAny(s, "eExXpP_ ") || strings.HasPrefix(s, "+") {
		return 0, false
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// BuildHTML renders Markdown as a standalone HTML page.
func BuildHTML(markdown, title string) string {
	var sb strings.Builder
	sb.WriteString("<!DOCTYPE html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><title>" + html.EscapeString(title) + "</title>")
	sb.WriteString("<style>body{font-family:system-ui,sans-serif;max-width:46rem;margin:2rem auto;padding:0 1rem;line-height:1.55}table{border-collapse:collapse}td,th{border:1px solid #999;padding:.3rem .6rem}th{background:#eee}pre,code{background:#f3f3f3}pre{padding:.6rem;overflow:auto}blockquote{margin-left:1rem;color:#555;font-style:italic}</style>")
	sb.WriteString("</head><body>\n")
	runs := func(rs []Run) string {
		var o strings.Builder
		for _, r := range rs {
			t := html.EscapeString(r.Text)
			if r.Code {
				t = "<code>" + t + "</code>"
			}
			if r.Bold {
				t = "<strong>" + t + "</strong>"
			}
			if r.Italic {
				t = "<em>" + t + "</em>"
			}
			o.WriteString(t)
		}
		return o.String()
	}
	open := ""
	closeList := func() {
		if open != "" {
			sb.WriteString("</" + open + ">\n")
			open = ""
		}
	}
	for _, b := range parseMarkdown(markdown) {
		if b.kind != bBullet && b.kind != bNumbered {
			closeList()
		}
		switch b.kind {
		case bHeading:
			fmt.Fprintf(&sb, "<h%d>%s</h%d>\n", b.level, runs(b.runs), b.level)
		case bParagraph:
			sb.WriteString("<p>" + runs(b.runs) + "</p>\n")
		case bQuote:
			sb.WriteString("<blockquote>" + runs(b.runs) + "</blockquote>\n")
		case bBullet, bNumbered:
			tag := "ul"
			if b.kind == bNumbered {
				tag = "ol"
			}
			if open != tag {
				closeList()
				sb.WriteString("<" + tag + ">\n")
				open = tag
			}
			sb.WriteString("<li>" + runs(b.runs) + "</li>\n")
		case bCode:
			sb.WriteString("<pre><code>" + html.EscapeString(b.code) + "</code></pre>\n")
		case bRule:
			sb.WriteString("<hr>\n")
		case bTable:
			sb.WriteString("<table>\n")
			for ri, row := range b.cells {
				sb.WriteString("<tr>")
				tag := "td"
				if ri == 0 {
					tag = "th"
				}
				for _, c := range row {
					sb.WriteString("<" + tag + ">" + runs(c) + "</" + tag + ">")
				}
				sb.WriteString("</tr>\n")
			}
			sb.WriteString("</table>\n")
		}
	}
	closeList()
	sb.WriteString("</body></html>\n")
	return sb.String()
}

// fenced lists the kinds whose content may arrive wrapped in a Markdown code
// fence (```html ... ```); the fence is removed before rendering.
var fenced = map[string]bool{"html": true, "svg": true, "json": true, "yaml": true, "xml": true}

var fenceLangs = map[string][]string{
	"html": {"html", "htm"},
	"svg":  {"svg", "xml", "html"},
	"json": {"json", "jsonc"},
	"yaml": {"yaml", "yml"},
	"xml":  {"xml"},
}

// stripFence removes one code fence wrapping the whole content, when its
// language tag is empty or matches kind. Anything else is returned unchanged.
func stripFence(content, kind string) string {
	c := strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
	if !strings.HasPrefix(c, "```") || !strings.HasSuffix(c, "```") || len(c) < 7 {
		return content
	}
	nl := strings.IndexByte(c, '\n')
	if nl < 0 {
		return content
	}
	lang := strings.ToLower(strings.TrimSpace(c[3:nl]))
	ok := lang == ""
	for _, l := range fenceLangs[kind] {
		if lang == l {
			ok = true
		}
	}
	body := c[nl+1 : len(c)-3]
	if !ok || strings.Contains(body, "\n```") || strings.HasPrefix(body, "```") {
		return content // another fence inside: not a single wrapped block
	}
	return strings.TrimSpace(body)
}

var (
	reHTMLTag = regexp.MustCompile(`(?i)<(head|body|style)[\s>/]`)
	reMDCode  = regexp.MustCompile("(?s)```.*?(?:```|$)|`[^`\n]*`")
)

// looksLikeHTML reports whether content is already an HTML document (rather
// than Markdown to be converted). Tags inside Markdown code spans or fences
// do not count.
func looksLikeHTML(content string) bool {
	c := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(content), "\ufeff")))
	return strings.HasPrefix(c, "<!doctype") || strings.HasPrefix(c, "<html") || reHTMLTag.MatchString(reMDCode.ReplaceAllString(c, ""))
}
