package tools

// Readers for text-like formats: plain text and source code, RTF and EML.
// They parse flat text with bounded loops and never recurse on untrusted
// depth, so they run in the hub process; the input is capped first.

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"path"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// ErrIsImage is returned by ExtractText for image files. They carry no
// extractable text; the cloud agent can show them to a vision model instead.
var ErrIsImage = errors.New("file is an image")

const (
	maxTextBytes  = 400 << 10 // text-like files are cut here (read_file keeps 40000 runes)
	maxParseInput = 8 << 20   // html/rtf/eml input cap
	maxMIMEParts  = 64
	maxMIMEDepth  = 6
)

var textExts = map[string]bool{}

func init() {
	for _, e := range strings.Fields(`.txt .text .md .markdown .rst .csv .tsv .log .json .jsonl .ndjson .yaml .yml .toml .ini .cfg .conf .env
		.properties .xml .svg .xsd .xsl .xslt .plist .gradle .go .mod .sum .py .pyi .js .mjs .cjs .jsx .ts .tsx .java .kt .kts .scala
		.c .h .cc .cpp .cxx .hpp .hh .cs .rs .rb .php .swift .m .mm .sh .bash .zsh .fish .ps1 .bat .cmd .pl .pm .lua .r .jl .sql .dart
		.ex .exs .erl .hs .clj .vue .svelte .css .scss .sass .less .tex .bib .diff .patch .proto .graphql .gql .tf .tfvars .hcl
		.dockerfile .makefile .mk .cmake .vb .asm .s .gitignore .editorconfig .srt .vtt .ics .vcf`) {
		textExts[e] = true
	}
}

var imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true,
	".tif": true, ".tiff": true, ".heic": true, ".heif": true, ".avif": true, ".ico": true}

// isImage reports image files (SVG counts as text: it is XML).
func isImage(ext, mimeType string, data []byte) bool {
	mt := strings.ToLower(mimeType)
	if strings.HasPrefix(mt, "image/") && !strings.HasPrefix(mt, "image/svg") {
		return true
	}
	if imageExts[ext] {
		return true
	}
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")), bytes.HasPrefix(data, []byte("\xff\xd8\xff")),
		bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")),
		len(data) > 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")),
		bytes.HasPrefix(data, []byte("BM")) && len(data) > 26 && ext == ".bmp":
		return true
	}
	return false
}

// textMimes are non-text/* media types that hold readable text.
func textMime(mt string) bool {
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = mt[:i]
	}
	mt = strings.ToLower(strings.TrimSpace(mt))
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/json", "application/xml", "application/yaml", "application/x-yaml", "application/toml",
		"application/javascript", "application/x-javascript", "application/x-sh", "application/sql", "application/x-ndjson",
		"application/ld+json", "application/x-httpd-php", "image/svg+xml":
		return true
	}
	return strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")
}

// looksLikeText samples the data: no NUL bytes, few control characters and
// mostly valid UTF-8.
func looksLikeText(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	if bytes.HasPrefix(b, []byte{0xff, 0xfe}) || bytes.HasPrefix(b, []byte{0xfe, 0xff}) || bytes.HasPrefix(b, []byte{0xef, 0xbb, 0xbf}) {
		return true
	}
	s := b[:min(len(b), 8192)]
	// Do not count a rune cut off by the sample end.
	for i := 1; i <= utf8.UTFMax && i <= len(s); i++ {
		if r, size := utf8.DecodeLastRune(s); r == utf8.RuneError && size <= 1 && len(s) == 8192 {
			s = s[:len(s)-1]
		} else {
			break
		}
	}
	ctrl, bad, total := 0, 0, 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRune(s[i:])
		i += size
		total++
		switch {
		case r == 0:
			return false
		case r == utf8.RuneError && size == 1:
			bad++
		case r < 0x20 && r != '\t' && r != '\n' && r != '\r' && r != '\f' && r != 0x1b:
			ctrl++
		}
	}
	return total > 0 && ctrl*50 <= total && bad*10 <= total
}

// textContent returns text-like data as UTF-8, handling BOMs and UTF-16.
func textContent(data []byte) string {
	if len(data) > maxTextBytes {
		data = data[:maxTextBytes]
	}
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}), bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		le := data[0] == 0xff
		data = data[2:]
		u := make([]uint16, 0, len(data)/2)
		for i := 0; i+1 < len(data); i += 2 {
			if le {
				u = append(u, uint16(data[i])|uint16(data[i+1])<<8)
			} else {
				u = append(u, uint16(data[i+1])|uint16(data[i])<<8)
			}
		}
		return string(utf16.Decode(u))
	case bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}):
		data = data[3:]
	}
	return strings.ToValidUTF8(string(data), "�")
}

// ---- RTF ----

// rtfDestinations are groups whose content is not body text.
var rtfSkip = map[string]bool{
	"fonttbl": true, "colortbl": true, "stylesheet": true, "info": true, "pict": true, "object": true, "header": true,
	"footer": true, "headerl": true, "headerr": true, "footerl": true, "footerr": true, "themedata": true,
	"colorschememapping": true, "datastore": true, "latentstyles": true, "listtable": true, "listoverridetable": true,
	"rsidtbl": true, "generator": true, "xmlnstbl": true, "fldinst": true, "bkmkstart": true, "bkmkend": true,
	"private": true, "revtbl": true, "mmathPr": true, "wgrffmtfilter": true, "fchars": true, "lchars": true,
}

// RTFToText converts RTF to plain text: control words are interpreted for
// paragraphs, tabs, special characters, \'hh and \uN escapes; font tables,
// pictures and similar destinations are dropped. Group nesting is capped.
func RTFToText(data []byte) string {
	if len(data) > maxParseInput {
		data = data[:maxParseInput]
	}
	const maxDepth = 200
	type state struct {
		skip bool
		uc   int
	}
	stack := []state{{uc: 1}}
	cur := state{uc: 1}
	var sb strings.Builder
	skipChars := 0
	n := len(data)
	for i := 0; i < n && sb.Len() < maxExtractOutput; i++ {
		c := data[i]
		switch c {
		case '{':
			if len(stack) >= maxDepth {
				return strings.TrimSpace(sb.String())
			}
			stack = append(stack, cur)
		case '}':
			if len(stack) > 1 {
				cur = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
		case '\r', '\n':
		case '\\':
			i++
			if i >= n {
				break
			}
			c = data[i]
			switch {
			case c == '\\' || c == '{' || c == '}':
				if !cur.skip {
					if skipChars > 0 {
						skipChars--
					} else {
						sb.WriteByte(c)
					}
				}
			case c == '\'':
				if i+2 < n {
					if v, err := strconv.ParseUint(string(data[i+1:i+3]), 16, 8); err == nil && !cur.skip {
						if skipChars > 0 {
							skipChars--
						} else {
							sb.WriteRune(cp1252(byte(v)))
						}
					}
					i += 2
				}
			case c == '*':
				// Ignorable destination: skip the rest of this group.
				cur.skip = true
			case c == '~':
				if !cur.skip {
					sb.WriteRune(' ')
				}
			case c == '-' || c == '_' || c == ':' || c == '|':
				if c == '_' && !cur.skip {
					sb.WriteRune('‑')
				}
			case c == '\n' || c == '\r':
				if !cur.skip {
					sb.WriteByte('\n')
				}
			case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
				j := i
				for j < n && ((data[j] >= 'a' && data[j] <= 'z') || (data[j] >= 'A' && data[j] <= 'Z')) {
					j++
				}
				word := string(data[i:j])
				k := j
				neg := false
				if k < n && data[k] == '-' {
					neg = true
					k++
				}
				ds := k
				for k < n && data[k] >= '0' && data[k] <= '9' && k-ds < 10 {
					k++
				}
				param, hasParam := 0, k > ds
				if hasParam {
					param, _ = strconv.Atoi(string(data[ds:k]))
					if neg {
						param = -param
					}
				}
				if k < n && data[k] == ' ' {
					k++ // delimiter space belongs to the control word
				}
				i = k - 1
				if rtfSkip[word] {
					cur.skip = true
				}
				if cur.skip {
					break
				}
				switch word {
				case "par", "sect", "page":
					sb.WriteString("\n")
				case "line":
					sb.WriteByte('\n')
				case "tab":
					sb.WriteByte('\t')
				case "row":
					sb.WriteByte('\n')
				case "cell":
					sb.WriteString(" | ")
				case "emdash":
					sb.WriteRune('—')
				case "endash":
					sb.WriteRune('–')
				case "bullet":
					sb.WriteRune('•')
				case "lquote":
					sb.WriteRune('‘')
				case "rquote":
					sb.WriteRune('’')
				case "ldblquote":
					sb.WriteRune('“')
				case "rdblquote":
					sb.WriteRune('”')
				case "uc":
					cur.uc = param
				case "u":
					if param < 0 {
						param += 65536
					}
					if skipChars > 0 {
						skipChars--
					}
					sb.WriteRune(rune(param))
					skipChars = cur.uc
				}
			}
		default:
			if cur.skip {
				break
			}
			if skipChars > 0 {
				skipChars--
				break
			}
			sb.WriteByte(c)
		}
	}
	out := sb.String()
	if !utf8.ValidString(out) {
		out = strings.ToValidUTF8(out, "�")
	}
	// Collapse the blank lines left by empty paragraphs.
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(out)
}

func cp1252(b byte) rune {
	if b >= 0x80 && b < 0xa0 {
		return []rune("€\u0081‚ƒ„…†‡ˆ‰Š‹Œ\u008dŽ\u008f\u0090‘’“”•–—˜™š›œ\u009džŸ")[b-0x80]
	}
	return rune(b)
}

// ---- EML ----

// EMLToText returns the main headers and the text body of an RFC 822 message,
// listing attachment names.
func EMLToText(data []byte) (string, error) {
	if len(data) > maxParseInput {
		data = data[:maxParseInput]
	}
	msg, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("not a readable email (.eml) file")
	}
	dec := &mime.WordDecoder{CharsetReader: charsetReader}
	var sb strings.Builder
	for _, h := range []string{"From", "To", "Cc", "Date", "Subject"} {
		if v := msg.Header.Get(h); v != "" {
			if d, err := dec.DecodeHeader(v); err == nil {
				v = d
			}
			sb.WriteString(h + ": " + strings.Join(strings.Fields(v), " ") + "\n")
		}
	}
	var atts []string
	parts := 0
	body := emlBody(msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body, 0, &parts, &atts)
	sb.WriteString("\n" + strings.TrimSpace(body))
	if len(atts) > 0 {
		sb.WriteString("\n\nAttachments: " + strings.Join(atts, ", "))
	}
	return strings.TrimSpace(sb.String()), nil
}

func charsetReader(cs string, in io.Reader) (io.Reader, error) {
	switch strings.ToLower(cs) {
	case "utf-8", "utf8", "us-ascii", "ascii":
		return in, nil
	case "iso-8859-1", "latin1", "windows-1252", "cp1252", "iso-8859-15":
		b, err := io.ReadAll(io.LimitReader(in, maxParseInput))
		if err != nil {
			return nil, err
		}
		var out strings.Builder
		for _, c := range b {
			out.WriteRune(cp1252(c))
		}
		return strings.NewReader(out.String()), nil
	}
	return nil, errors.New("unsupported charset")
}

func emlBody(ctype, cte string, r io.Reader, depth int, parts *int, atts *[]string) string {
	*parts++
	if ctype == "" {
		ctype = "text/plain"
	}
	mt, params, err := mime.ParseMediaType(ctype)
	if err != nil {
		mt = "text/plain"
	}
	if strings.HasPrefix(mt, "multipart/") {
		if depth >= maxMIMEDepth || params["boundary"] == "" {
			return ""
		}
		mr := multipart.NewReader(r, params["boundary"])
		var plain, htmlText string
		for *parts < maxMIMEParts {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			if fn := p.FileName(); fn != "" {
				*atts = append(*atts, cleanName(fn))
				*parts++
				continue
			}
			txt := emlBody(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p, depth+1, parts, atts)
			ptype := strings.ToLower(p.Header.Get("Content-Type"))
			switch {
			case strings.HasPrefix(ptype, "text/html"):
				if htmlText == "" {
					htmlText = txt
				}
			case strings.HasPrefix(ptype, "multipart/"), ptype == "", strings.HasPrefix(ptype, "text/plain"):
				if plain == "" {
					plain = txt
				}
			}
		}
		if plain != "" {
			return plain
		}
		return htmlText
	}
	if !strings.HasPrefix(mt, "text/") {
		return ""
	}
	var rd io.Reader = io.LimitReader(r, maxParseInput)
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "base64":
		rd = base64.NewDecoder(base64.StdEncoding, &stripNL{rd})
	case "quoted-printable":
		rd = quotedprintable.NewReader(rd)
	}
	raw, _ := io.ReadAll(io.LimitReader(rd, maxParseInput))
	if cs := strings.ToLower(params["charset"]); cs != "" && cs != "utf-8" && cs != "us-ascii" {
		if cr, err := charsetReader(cs, bytes.NewReader(raw)); err == nil {
			raw, _ = io.ReadAll(cr)
		}
	}
	text := strings.ToValidUTF8(string(raw), "�")
	if mt == "text/html" {
		return HTMLToText(strings.NewReader(text))
	}
	return text
}

// stripNL drops line breaks and spaces so base64 bodies decode cleanly.
type stripNL struct{ r io.Reader }

func (s *stripNL) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	w := 0
	for _, c := range p[:n] {
		if c != '\n' && c != '\r' && c != ' ' && c != '\t' {
			p[w] = c
			w++
		}
	}
	return w, err
}

// fileExt is the lower-case extension of a file name.
func fileExt(name string) string { return strings.ToLower(path.Ext(name)) }
