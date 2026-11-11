package tools

// Readers for zip-based documents (docx, pptx, odt/ods/odp, epub) and plain
// zip archives. The functions ending in "Text" run inside the sandboxed
// worker (sandbox.go); the parent only picks the kind and checks the zip
// directory first. Every reader bounds entry count, bytes read per entry,
// XML nesting depth and output size, so a hostile file costs bounded time
// and memory even before the worker's own limits apply.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const (
	kindDOCX = "docx"
	kindPPTX = "pptx"
	kindODF  = "odf"
	kindEPUB = "epub"
	kindZIP  = "zip"

	officeUnzipLimit  = 64 << 20 // declared unpacked size, all entries
	officeMaxEntries  = 4096
	maxEntryRead      = 16 << 20 // bytes read from any one XML/HTML entry
	maxXMLDepth       = 256
	maxXMLTokens      = 4_000_000
	maxZipListEntries = 1000
)

var errTooDeep = errors.New("xml nesting too deep")

func extractZipKind(ctx context.Context, kind string, data []byte, label string) (string, error) {
	if kind != kindZIP {
		if err := checkZip(data, officeUnzipLimit, officeMaxEntries); err != nil {
			return "", fmt.Errorf("not a valid %s file (or it is too large when unpacked)", label)
		}
	}
	txt, err := runExtract(ctx, kind, data)
	return txt, friendlyExtractErr(err, "not a valid "+label+" file", "could not read the "+label+" file")
}

// zipWorkerText runs inside the worker.
func zipWorkerText(kind string, data []byte, budget int) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	if kind != kindZIP {
		if err := checkZip(data, officeUnzipLimit, officeMaxEntries); err != nil {
			return "", err
		}
	}
	z := &zipDoc{zr: zr, byName: map[string]*zip.File{}}
	for _, f := range zr.File {
		z.byName[f.Name] = f
	}
	switch kind {
	case kindDOCX:
		return z.docx(budget)
	case kindPPTX:
		return z.pptx(budget)
	case kindODF:
		return z.odf(budget)
	case kindEPUB:
		return z.epub(budget)
	case kindZIP:
		return z.list(), nil
	}
	return "", errors.New("unknown kind")
}

type zipDoc struct {
	zr     *zip.Reader
	byName map[string]*zip.File
}

func (z *zipDoc) open(name string) (io.ReadCloser, error) {
	f := z.byName[name]
	if f == nil {
		return nil, errors.New("missing " + name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	return &limitedRC{io.LimitReader(rc, maxEntryRead), rc}, nil
}

type limitedRC struct {
	io.Reader
	c io.Closer
}

func (l *limitedRC) Close() error { return l.c.Close() }

func (z *zipDoc) readAll(name string) ([]byte, error) {
	rc, err := z.open(name)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// list shows the entries of an archive without unpacking anything.
func (z *zipDoc) list() string {
	var sb strings.Builder
	n := len(z.zr.File)
	var total uint64
	for _, f := range z.zr.File {
		total += f.UncompressedSize64
	}
	fmt.Fprintf(&sb, "Zip archive: %d entries, %s unpacked\n\n", n, humanSize(total))
	for i, f := range z.zr.File {
		if i >= maxZipListEntries {
			fmt.Fprintf(&sb, "... and %d more entries\n", n-i)
			break
		}
		name := cleanName(f.Name)
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			fmt.Fprintf(&sb, "%s\n", name)
			continue
		}
		fmt.Fprintf(&sb, "%s\t%s\n", name, humanSize(f.UncompressedSize64))
	}
	return strings.TrimSpace(sb.String())
}

func cleanName(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '�' {
			return '?'
		}
		return r
	}, s)
}

func humanSize(n uint64) string {
	switch {
	case n < 1<<10:
		return strconv.FormatUint(n, 10) + " B"
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

// ---- docx ----

func (z *zipDoc) docx(budget int) (string, error) {
	rc, err := z.open("word/document.xml")
	if err != nil {
		return "", err
	}
	defer rc.Close()
	return docxText(rc), nil
}

// ---- pptx ----

type relEntry struct{ ID, Type, Target string }

func (z *zipDoc) rels(partPath string) []relEntry {
	dir, file := path.Split(partPath)
	b, err := z.readAll(dir + "_rels/" + file + ".rels")
	if err != nil {
		return nil
	}
	var out []relEntry
	dec := xml.NewDecoder(bytes.NewReader(b))
	for tokens := 0; tokens < maxXMLTokens; tokens++ {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			var r relEntry
			external := false
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "Id":
					r.ID = a.Value
				case "Type":
					r.Type = a.Value
				case "Target":
					r.Target = a.Value
				case "TargetMode":
					external = a.Value == "External"
				}
			}
			if !external {
				out = append(out, r)
			}
		}
	}
	return out
}

// resolve joins a relationship target to the part that owns it.
func resolve(owner, target string) string {
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(path.Clean(target), "/")
	}
	return path.Clean(path.Join(path.Dir(owner), target))
}

func (z *zipDoc) pptx(budget int) (string, error) {
	// Slide order from presentation.xml (sldIdLst) and its relationships.
	var slides []string
	if b, err := z.readAll("ppt/presentation.xml"); err == nil {
		rel := map[string]string{}
		for _, r := range z.rels("ppt/presentation.xml") {
			rel[r.ID] = resolve("ppt/presentation.xml", r.Target)
		}
		dec := xml.NewDecoder(bytes.NewReader(b))
		for tokens := 0; tokens < maxXMLTokens; tokens++ {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sldId" {
				for _, a := range se.Attr {
					if a.Name.Local == "id" && a.Name.Space != "" {
						if t, ok := rel[a.Value]; ok {
							slides = append(slides, t)
						}
					}
				}
			}
		}
	}
	if len(slides) == 0 {
		for name := range z.byName {
			if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
				slides = append(slides, name)
			}
		}
		sort.Slice(slides, func(i, j int) bool {
			ni, nj := trailingNum(slides[i]), trailingNum(slides[j])
			if ni != nj {
				return ni < nj
			}
			return slides[i] < slides[j]
		})
	}
	if len(slides) == 0 {
		return "", errors.New("no slides")
	}
	var sb strings.Builder
	for i, s := range slides {
		if sb.Len() >= budget {
			sb.WriteString("\n... (more slides)\n")
			break
		}
		fmt.Fprintf(&sb, "--- Slide %d ---\n", i+1)
		rc, err := z.open(s)
		if err != nil {
			continue
		}
		txt, _ := drawingText(rc)
		rc.Close()
		sb.WriteString(txt)
		sb.WriteString("\n")
		for _, r := range z.rels(s) {
			if strings.HasSuffix(r.Type, "/notesSlide") {
				if nrc, err := z.open(resolve(s, r.Target)); err == nil {
					nt, _ := drawingText(nrc)
					nrc.Close()
					if nt = strings.TrimSpace(nt); nt != "" {
						sb.WriteString("Notes: " + nt + "\n")
					}
				}
			}
		}
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String()), nil
}

func trailingNum(name string) int {
	name = strings.TrimSuffix(path.Base(name), path.Ext(name))
	i := len(name)
	for i > 0 && name[i-1] >= '0' && name[i-1] <= '9' {
		i--
	}
	n, _ := strconv.Atoi(name[i:])
	return n
}

// drawingText extracts the text of a DrawingML part (slide, notes): a:t runs,
// one line per a:p, " | " between table cells. Field text (slide numbers)
// and nesting deeper than maxXMLDepth are skipped / refused.
func drawingText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	var sb strings.Builder
	depth, fld, cell := 0, 0, 0
	inT := false
	for tokens := 0; tokens < maxXMLTokens && sb.Len() < maxExtractOutput; tokens++ {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxXMLDepth {
				return strings.TrimSpace(sb.String()), errTooDeep
			}
			switch t.Name.Local {
			case "t":
				inT = true
			case "fld":
				fld++
			case "tc":
				cell++
			case "br":
				sb.WriteByte('\n')
			case "tab":
				sb.WriteByte('\t')
			}
		case xml.EndElement:
			depth--
			switch t.Name.Local {
			case "t":
				inT = false
			case "fld":
				fld--
			case "p":
				s := sb.String()
				switch {
				case cell > 0:
					if s != "" && !strings.HasSuffix(s, " ") && !strings.HasSuffix(s, "\n") {
						sb.WriteByte(' ')
					}
				case s != "" && !strings.HasSuffix(s, "\n"):
					sb.WriteByte('\n')
				}
			case "tc":
				if cell > 0 {
					cell--
				}
				s := strings.TrimRight(sb.String(), " ")
				sb.Reset()
				sb.WriteString(s)
				sb.WriteString(" | ")
			case "tr":
				s := strings.TrimSuffix(sb.String(), " | ")
				sb.Reset()
				sb.WriteString(s)
				sb.WriteByte('\n')
			}
		case xml.CharData:
			if inT && fld == 0 {
				sb.Write(t)
			}
		}
	}
	return strings.TrimSpace(sb.String()), nil
}

// ---- OpenDocument (odt, ods, odp) ----

func (z *zipDoc) odf(budget int) (string, error) {
	rc, err := z.open("content.xml")
	if err != nil {
		return "", err
	}
	defer rc.Close()
	return odfText(rc, min(budget, maxExtractOutput))
}

func odfText(r io.Reader, budget int) (string, error) {
	dec := xml.NewDecoder(r)
	var sb strings.Builder
	depth, inCell, inNotes := 0, 0, 0
	page := 0
	inPara := 0
	space := func() {
		if s := sb.String(); s != "" && !strings.HasSuffix(s, " ") && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, "\t") {
			sb.WriteByte(' ')
		}
	}
	nl := func() {
		if s := sb.String(); s != "" && !strings.HasSuffix(s, "\n") {
			sb.WriteByte('\n')
		}
	}
	for tokens := 0; tokens < maxXMLTokens && sb.Len() < budget; tokens++ {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxXMLDepth {
				return strings.TrimSpace(sb.String()), errTooDeep
			}
			switch t.Name.Local {
			case "page":
				page++
				nl()
				fmt.Fprintf(&sb, "--- Slide %d ---\n", page)
			case "notes":
				inNotes++
				nl()
				sb.WriteString("Notes: ")
			case "table":
				nl()
				for _, a := range t.Attr {
					if a.Name.Local == "name" && a.Name.Space != "" && inCell == 0 {
						fmt.Fprintf(&sb, "## %s\n", a.Value)
					}
				}
			case "table-cell", "covered-table-cell":
				inCell++
			case "p", "h":
				inPara++
			case "tab":
				sb.WriteByte('\t')
			case "line-break":
				sb.WriteByte('\n')
			case "s":
				n := 1
				for _, a := range t.Attr {
					if a.Name.Local == "c" {
						if v, err := strconv.Atoi(a.Value); err == nil && v > 0 && v < 100 {
							n = v
						}
					}
				}
				sb.WriteString(strings.Repeat(" ", n))
			case "list-item":
				nl()
				sb.WriteString("- ")
			}
		case xml.EndElement:
			depth--
			switch t.Name.Local {
			case "p", "h":
				if inPara > 0 {
					inPara--
				}
				if inCell > 0 {
					space()
				} else {
					nl()
				}
			case "notes":
				inNotes--
				nl()
			case "table-cell", "covered-table-cell":
				if inCell > 0 {
					inCell--
				}
				if t.Name.Local == "table-cell" {
					s := strings.TrimRight(sb.String(), " ")
					sb.Reset()
					sb.WriteString(s)
					sb.WriteByte('\t')
				}
			case "table-row":
				s := strings.TrimRight(sb.String(), " \t")
				sb.Reset()
				sb.WriteString(s)
				nl()
			}
		case xml.CharData:
			if inPara > 0 {
				sb.Write(t)
			}
		}
	}
	out := strings.TrimSpace(sb.String())
	return out, nil
}

// ---- EPUB ----

func (z *zipDoc) epub(budget int) (string, error) {
	var chapters []string
	title := ""
	if b, err := z.readAll("META-INF/container.xml"); err == nil {
		opf := ""
		dec := xml.NewDecoder(bytes.NewReader(b))
		for tokens := 0; tokens < 10000; tokens++ {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "rootfile" {
				for _, a := range se.Attr {
					if a.Name.Local == "full-path" {
						opf = path.Clean(a.Value)
					}
				}
				break
			}
		}
		if opf != "" {
			chapters, title = z.spine(opf)
		}
	}
	if len(chapters) == 0 {
		for name := range z.byName {
			l := strings.ToLower(name)
			if strings.HasSuffix(l, ".xhtml") || strings.HasSuffix(l, ".html") || strings.HasSuffix(l, ".htm") {
				chapters = append(chapters, name)
			}
		}
		sort.Strings(chapters)
	}
	if len(chapters) == 0 {
		return "", errors.New("no chapters")
	}
	var sb strings.Builder
	if title != "" {
		sb.WriteString("Title: " + title + "\n\n")
	}
	for i, c := range chapters {
		if sb.Len() >= budget {
			sb.WriteString("\n... (more chapters)\n")
			break
		}
		rc, err := z.open(c)
		if err != nil {
			continue
		}
		txt := HTMLToText(rc)
		rc.Close()
		if strings.TrimSpace(txt) == "" {
			continue
		}
		fmt.Fprintf(&sb, "## Chapter %d (%s)\n\n%s\n\n", i+1, cleanName(path.Base(c)), txt)
	}
	return strings.TrimSpace(sb.String()), nil
}

// spine reads the OPF package: chapter files in reading order and the title.
func (z *zipDoc) spine(opf string) (chapters []string, title string) {
	b, err := z.readAll(opf)
	if err != nil {
		return nil, ""
	}
	manifest := map[string]string{}
	var order []string
	dec := xml.NewDecoder(bytes.NewReader(b))
	inTitle := false
	depth := 0
	for tokens := 0; tokens < maxXMLTokens; tokens++ {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxXMLDepth {
				return nil, ""
			}
			switch t.Name.Local {
			case "item":
				var id, href, mt string
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "id":
						id = a.Value
					case "href":
						href = a.Value
					case "media-type":
						mt = a.Value
					}
				}
				if strings.Contains(mt, "html") || strings.Contains(mt, "xml") {
					manifest[id] = href
				}
			case "itemref":
				for _, a := range t.Attr {
					if a.Name.Local == "idref" {
						order = append(order, a.Value)
					}
				}
			case "title":
				inTitle = title == ""
			}
		case xml.EndElement:
			depth--
			if t.Name.Local == "title" {
				inTitle = false
			}
		case xml.CharData:
			if inTitle {
				title += strings.TrimSpace(string(t))
			}
		}
	}
	for _, id := range order {
		if href, ok := manifest[id]; ok {
			if i := strings.IndexAny(href, "#?"); i >= 0 {
				href = href[:i]
			}
			chapters = append(chapters, resolve(opf, unescapeURL(href)))
		}
	}
	return chapters, title
}

func unescapeURL(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				sb.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}
