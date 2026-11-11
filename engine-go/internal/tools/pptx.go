package tools

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// BuildPPTX renders Markdown as a 16:9 .pptx presentation (Office Open XML,
// written by hand). Slides start at each "# Title" heading or after a "---"
// line. A "## Heading" opens a slide too when it is the first thing in a
// "---" section. Bullet and numbered lists, bold/italic/code and simple
// tables are supported; a line "Notes:" starts the speaker notes, which run
// to the end of the slide. Slides that would overflow are continued on
// further slides.

const (
	maxSlides = 200

	emuW = 12192000 // 13.333 in
	emuH = 6858000  // 7.5 in

	marginX    = 609600 // 0.667 in
	contentW   = emuW - 2*marginX
	titleY     = 380000
	titleH     = 1000000
	bodyTopT   = 1550000 // body top when the slide has a title
	bodyTopNT  = 600000  // ... and when it has none
	bodyBottom = 6450000
)

type slideContent struct {
	title    string
	blocks   []block
	notes    []string
	subtitle bool // title slide layout
}

// splitSlides turns the Markdown into slides.
func splitSlides(src string) []slideContent {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(src, "\n")
	var slides []slideContent
	var body, notes []string
	title := ""
	inNotes := false
	flush := func() {
		blocks := parseMarkdown(strings.Join(body, "\n"))
		for len(blocks) > 0 && blocks[0].kind == bRule {
			blocks = blocks[1:]
		}
		if title == "" && len(blocks) > 0 && blocks[0].kind == bHeading && blocks[0].level <= 2 {
			title = plain(blocks[0].runs)
			blocks = blocks[1:]
		}
		var nt []string
		for _, p := range strings.Split(strings.Join(notes, "\n"), "\n\n") {
			if p = strings.TrimSpace(p); p != "" {
				nt = append(nt, strings.Join(strings.Fields(p), " "))
			}
		}
		if title != "" || len(blocks) > 0 || len(nt) > 0 {
			slides = append(slides, slideContent{title: title, blocks: blocks, notes: nt})
		}
		body, notes, title, inNotes = nil, nil, "", false
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		trim := strings.TrimSpace(l)
		if !inNotes && (strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~")) {
			fence := trim[:3]
			body = append(body, l)
			for i++; i < len(lines); i++ {
				body = append(body, lines[i])
				if strings.HasPrefix(strings.TrimSpace(lines[i]), fence) {
					break
				}
			}
			continue
		}
		switch {
		case isSlideSep(trim):
			flush()
		case reHeading.MatchString(trim) && len(reHeading.FindStringSubmatch(trim)[1]) == 1:
			flush()
			title = strings.TrimSpace(reHeading.FindStringSubmatch(trim)[2])
		case strings.HasPrefix(strings.ToLower(trim), "notes:"):
			inNotes = true
			if rest := strings.TrimSpace(trim[len("notes:"):]); rest != "" {
				notes = append(notes, rest)
			}
		case inNotes:
			notes = append(notes, l)
		default:
			body = append(body, l)
		}
	}
	flush()
	// A first slide with a title and only a few plain paragraphs is the title slide.
	if len(slides) > 0 && slides[0].title != "" {
		only := true
		for _, b := range slides[0].blocks {
			if b.kind != bParagraph {
				only = false
			}
		}
		slides[0].subtitle = only && len(slides[0].blocks) <= 3
	}
	return slides
}

func isSlideSep(trim string) bool {
	return len(trim) >= 3 && strings.Trim(trim, "-") == ""
}

// ---- layout ----

// A page is one rendered slide: the content split into stacked groups.
type pptxPage struct {
	title  string
	groups []pptxGroup
	notes  []string
	layout int // 1 title slide, 2 title and content
	size   int // body font size (points)
}

type pptxGroup struct {
	blocks []block // text blocks, or a single table
	table  bool
}

func textLines(runs []Run, size int, width int) int {
	chars := len([]rune(plain(runs)))
	perLine := int(float64(width) / 12700 / (float64(size) * 0.52))
	if perLine < 8 {
		perLine = 8
	}
	n := (chars + perLine - 1) / perLine
	if n < 1 {
		n = 1
	}
	return n
}

// blockHeight estimates the height of a block in EMU at a font size.
func blockHeight(b block, size int) int {
	if b.kind == bTable {
		return tableRowH(len(b.cells)) * len(b.cells)
	}
	sz := size
	indent := 0
	switch b.kind {
	case bBullet, bNumbered:
		lv := min(b.level, 4)
		indent = 342900 * (lv + 1)
		sz -= 2 * lv
	case bHeading:
		sz += 2
	case bCode:
		lines := strings.Count(b.code, "\n") + 1
		return lines*(size-4)*12700*6/5 + 120000
	}
	n := textLines(b.runs, sz, contentW-indent)
	return n*sz*12700*6/5 + sz*12700*4/10
}

func tableRowH(rows int) int {
	if rows > 8 {
		return 330000
	}
	return 420000
}

func tableFont(rows int) int {
	if rows > 8 {
		return 12
	}
	return 14
}

// paginate splits a slide into pages that fit.
func paginate(s slideContent) []pptxPage {
	top := bodyTopT
	if s.title == "" {
		top = bodyTopNT
	}
	budget := bodyBottom - top
	if s.subtitle {
		return []pptxPage{{title: s.title, groups: []pptxGroup{{blocks: s.blocks}}, notes: s.notes, layout: 1, size: 24}}
	}
	// Split long tables first (the header repeats).
	var items []block
	for _, b := range s.blocks {
		if b.kind == bTable && len(b.cells) > 11 {
			hdr, rest := b.cells[0], b.cells[1:]
			for len(rest) > 0 {
				n := min(len(rest), 10)
				items = append(items, block{kind: bTable, cells: append([][][]Run{hdr}, rest[:n]...)})
				rest = rest[n:]
			}
			continue
		}
		items = append(items, b)
	}
	var pages []pptxPage
	var cur []block
	used := 0
	emit := func() {
		if len(cur) > 0 || len(pages) == 0 {
			pages = append(pages, pptxPage{title: s.title, groups: groupBlocks(cur), layout: 2})
		}
		cur, used = nil, 0
	}
	for _, b := range items {
		h := blockHeight(b, 18)
		if used+h > budget && len(cur) > 0 {
			emit()
		}
		cur = append(cur, b)
		used += h
	}
	emit()
	for i := range pages {
		pages[i].size = fitSize(pages[i].groups, budget)
		if i > 0 && pages[i].title != "" {
			pages[i].title += " (cont.)"
		}
	}
	pages[len(pages)-1].notes = s.notes
	return pages
}

func groupBlocks(bs []block) []pptxGroup {
	var out []pptxGroup
	for _, b := range bs {
		if b.kind == bTable {
			out = append(out, pptxGroup{blocks: []block{b}, table: true})
			continue
		}
		if n := len(out); n > 0 && !out[n-1].table {
			out[n-1].blocks = append(out[n-1].blocks, b)
		} else {
			out = append(out, pptxGroup{blocks: []block{b}})
		}
	}
	return out
}

func groupsHeight(gs []pptxGroup, size int) int {
	h := 0
	for _, g := range gs {
		for _, b := range g.blocks {
			h += blockHeight(b, size)
		}
		h += 100000
	}
	return h
}

func fitSize(gs []pptxGroup, budget int) int {
	for _, sz := range []int{28, 24, 22, 20, 18} {
		if groupsHeight(gs, sz) <= budget {
			return sz
		}
	}
	return 18
}

// ---- XML ----

const (
	nsA     = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`
	xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	relNS   = `http://schemas.openxmlformats.org/officeDocument/2006/relationships/`
)

func rels(items ...[3]string) string {
	var sb strings.Builder
	sb.WriteString(xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for _, it := range items {
		fmt.Fprintf(&sb, `<Relationship Id="%s" Type="%s" Target="%s"/>`, it[0], it[1], it[2])
	}
	sb.WriteString(`</Relationships>`)
	return sb.String()
}

func pptxRuns(runs []Run, size int, forceBold bool, color string) string {
	var sb strings.Builder
	for _, r := range runs {
		if r.Text == "" {
			continue
		}
		attrs := fmt.Sprintf(` lang="en-US" sz="%d" dirty="0"`, size*100)
		if r.Bold || forceBold {
			attrs += ` b="1"`
		}
		if r.Italic {
			attrs += ` i="1"`
		}
		inner := ""
		if color != "" {
			inner += `<a:solidFill><a:srgbClr val="` + color + `"/></a:solidFill>`
		}
		if r.Code {
			inner += `<a:latin typeface="Consolas"/><a:cs typeface="Consolas"/>`
		}
		fmt.Fprintf(&sb, `<a:r><a:rPr%s>%s</a:rPr><a:t>%s</a:t></a:r>`, attrs, inner, xmlEscape(r.Text))
	}
	return sb.String()
}

func pptxPara(b block, size int) string {
	switch b.kind {
	case bBullet, bNumbered:
		lv := min(b.level, 4)
		sz := size - 2*lv
		marL := 342900 * (lv + 1)
		bu := `<a:buFont typeface="Arial"/><a:buChar char="&#8226;"/>`
		if lv%2 == 1 {
			bu = `<a:buFont typeface="Arial"/><a:buChar char="&#8211;"/>`
		}
		if b.kind == bNumbered {
			bu = fmt.Sprintf(`<a:buFont typeface="+mj-lt"/><a:buAutoNum type="arabicPeriod" startAt="%d"/>`, max(b.number, 1))
		}
		return fmt.Sprintf(`<a:p><a:pPr marL="%d" indent="-342900" lvl="%d"><a:spcBef><a:spcPts val="600"/></a:spcBef>%s</a:pPr>%s</a:p>`, marL, lv, bu, pptxRuns(b.runs, sz, false, ""))
	case bHeading:
		return fmt.Sprintf(`<a:p><a:pPr marL="0" indent="0"><a:spcBef><a:spcPts val="900"/></a:spcBef><a:buNone/></a:pPr>%s</a:p>`, pptxRuns(b.runs, size+2, true, "1E3A5F"))
	case bQuote:
		return fmt.Sprintf(`<a:p><a:pPr marL="342900" indent="0"><a:spcBef><a:spcPts val="600"/></a:spcBef><a:buNone/></a:pPr>%s</a:p>`, pptxRuns(italicize(b.runs), size, false, "4B5563"))
	case bCode:
		var sb strings.Builder
		for _, ln := range strings.Split(b.code, "\n") {
			fmt.Fprintf(&sb, `<a:p><a:pPr marL="0" indent="0"><a:buNone/></a:pPr>%s</a:p>`, pptxRuns([]Run{{Text: ln, Code: true}}, size-4, false, "111827"))
		}
		return sb.String()
	case bRule:
		return ""
	}
	return fmt.Sprintf(`<a:p><a:pPr marL="0" indent="0"><a:spcBef><a:spcPts val="600"/></a:spcBef><a:buNone/></a:pPr>%s</a:p>`, pptxRuns(b.runs, size, false, ""))
}

func italicize(rs []Run) []Run {
	out := make([]Run, len(rs))
	for i, r := range rs {
		r.Italic = true
		out[i] = r
	}
	return out
}

func spXfrm(x, y, w, h int) string {
	return fmt.Sprintf(`<a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>`, x, y, w, h)
}

func pptxTable(id int, b block, y int) (string, int) {
	cols := len(b.cells[0])
	rowsN := len(b.cells)
	rh, fs := tableRowH(rowsN), tableFont(rowsN)
	var sb strings.Builder
	colW := contentW / cols
	fmt.Fprintf(&sb, `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="%d" name="Table %d"/><p:cNvGraphicFramePr><a:graphicFrameLocks noGrp="1"/></p:cNvGraphicFramePr><p:nvPr/></p:nvGraphicFramePr><p:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></p:xfrm><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/table"><a:tbl><a:tblPr firstRow="1" bandRow="1"/><a:tblGrid>`,
		id, id, marginX, y, colW*cols, rh*rowsN)
	for i := 0; i < cols; i++ {
		fmt.Fprintf(&sb, `<a:gridCol w="%d"/>`, colW)
	}
	sb.WriteString(`</a:tblGrid>`)
	ln := func(tag string) string {
		return `<a:` + tag + ` w="6350"><a:solidFill><a:srgbClr val="D1D5DB"/></a:solidFill></a:` + tag + `>`
	}
	for ri, row := range b.cells {
		fmt.Fprintf(&sb, `<a:tr h="%d">`, rh)
		for ci := 0; ci < cols; ci++ {
			var cell []Run
			if ci < len(row) {
				cell = row[ci]
			}
			fill, color := "FFFFFF", "111827"
			switch {
			case ri == 0:
				fill, color = "2563EB", "FFFFFF"
			case ri%2 == 0:
				fill = "F3F4F6"
			}
			body := pptxRuns(cell, fs, ri == 0, color)
			if body == "" {
				body = fmt.Sprintf(`<a:endParaRPr lang="en-US" sz="%d"/>`, fs*100)
			}
			fmt.Fprintf(&sb, `<a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p>%s</a:p></a:txBody><a:tcPr marL="91440" marR="91440" marT="45720" marB="45720" anchor="ctr">%s%s%s%s<a:solidFill><a:srgbClr val="%s"/></a:solidFill></a:tcPr></a:tc>`,
				body, ln("lnL"), ln("lnR"), ln("lnT"), ln("lnB"), fill)
		}
		sb.WriteString(`</a:tr>`)
	}
	sb.WriteString(`</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`)
	return sb.String(), rh * rowsN
}

const spTreeHead = `<p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`

func slideXML(pg pptxPage) string {
	var sb strings.Builder
	sb.WriteString(xmlHead + `<p:sld ` + nsA + `><p:cSld>` + spTreeHead)
	id := 2
	phTitle := "title"
	if pg.layout == 1 {
		phTitle = "ctrTitle"
	}
	if pg.title != "" {
		fmt.Fprintf(&sb, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Title %d"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="%s"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr><a:normAutofit/></a:bodyPr><a:lstStyle/><a:p><a:r><a:rPr lang="en-US" dirty="0"/><a:t>%s</a:t></a:r></a:p></p:txBody></p:sp>`,
			id, id, phTitle, xmlEscape(pg.title))
		id++
	}
	if pg.layout == 1 {
		var paras strings.Builder
		for _, g := range pg.groups {
			for _, b := range g.blocks {
				fmt.Fprintf(&paras, `<a:p><a:r><a:rPr lang="en-US" dirty="0"/><a:t>%s</a:t></a:r></a:p>`, xmlEscape(plain(b.runs)))
			}
		}
		if paras.Len() > 0 {
			fmt.Fprintf(&sb, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Subtitle %d"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="subTitle" idx="1"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody></p:sp>`, id, id, paras.String())
		}
	} else {
		y := bodyTopT
		if pg.title == "" {
			y = bodyTopNT
		}
		first := true
		for _, g := range pg.groups {
			if g.table {
				x, h := pptxTable(id, g.blocks[0], y)
				sb.WriteString(x)
				id++
				y += h + 200000
				continue
			}
			h := 0
			var paras strings.Builder
			for _, b := range g.blocks {
				h += blockHeight(b, pg.size)
				paras.WriteString(pptxPara(b, pg.size))
			}
			h += 100000
			if y+h > bodyBottom {
				h = bodyBottom - y
			}
			h = max(h, 400000)
			if first {
				// The first text group is the layout's body placeholder.
				fmt.Fprintf(&sb, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Content %d"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph idx="1"/></p:nvPr></p:nvSpPr><p:spPr>%s</p:spPr><p:txBody><a:bodyPr><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody></p:sp>`,
					id, id, spXfrm(marginX, y, contentW, h), paras.String())
			} else {
				fmt.Fprintf(&sb, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Text %d"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr>%s<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr wrap="square" rtlCol="0"><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody></p:sp>`,
					id, id, spXfrm(marginX, y, contentW, h), paras.String())
			}
			first = false
			id++
			y += h + 100000
		}
	}
	sb.WriteString(`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>`)
	return sb.String()
}

func notesXML(notes []string) string {
	var paras strings.Builder
	for _, n := range notes {
		fmt.Fprintf(&paras, `<a:p><a:r><a:rPr lang="en-US" dirty="0"/><a:t>%s</a:t></a:r></a:p>`, xmlEscape(n))
	}
	return xmlHead + `<p:notes ` + nsA + `><p:cSld>` + spTreeHead +
		`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Slide Image Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1" noRot="1" noChangeAspect="1"/></p:cNvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:spPr/></p:sp>` +
		`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Notes Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/>` + paras.String() + `</p:txBody></p:sp>` +
		`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:notes>`
}

const ctPrefix = `application/vnd.openxmlformats-officedocument.`

// BuildPPTX renders Markdown as a presentation.
func BuildPPTX(markdown, title string) ([]byte, error) {
	slides := splitSlides(markdown)
	if len(slides) == 0 {
		return nil, errors.New("no slides found: use '# Title' or '---' to start a slide")
	}
	var pages []pptxPage
	for _, s := range slides {
		pages = append(pages, paginate(s)...)
	}
	if len(pages) > maxSlides {
		return nil, fmt.Errorf("too many slides (max %d)", maxSlides)
	}
	hasNotes := false
	for _, p := range pages {
		if len(p.notes) > 0 {
			hasNotes = true
		}
	}

	var parts [][2]string
	add := func(name, data string) { parts = append(parts, [2]string{name, data}) }
	override := func(part, ct string) string {
		return `<Override PartName="` + part + `" ContentType="` + ct + `"/>`
	}

	ct := xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
		override("/ppt/presentation.xml", ctPrefix+"presentationml.presentation.main+xml") +
		override("/ppt/slideMasters/slideMaster1.xml", ctPrefix+"presentationml.slideMaster+xml") +
		override("/ppt/slideLayouts/slideLayout1.xml", ctPrefix+"presentationml.slideLayout+xml") +
		override("/ppt/slideLayouts/slideLayout2.xml", ctPrefix+"presentationml.slideLayout+xml") +
		override("/ppt/theme/theme1.xml", ctPrefix+"theme+xml") +
		override("/ppt/presProps.xml", ctPrefix+"presentationml.presProps+xml") +
		override("/ppt/viewProps.xml", ctPrefix+"presentationml.viewProps+xml") +
		override("/ppt/tableStyles.xml", ctPrefix+"presentationml.tableStyles+xml") +
		override("/docProps/core.xml", "application/vnd.openxmlformats-package.core-properties+xml") +
		override("/docProps/app.xml", ctPrefix+"extended-properties+xml")
	if hasNotes {
		ct += override("/ppt/notesMasters/notesMaster1.xml", ctPrefix+"presentationml.notesMaster+xml") +
			override("/ppt/theme/theme2.xml", ctPrefix+"theme+xml")
	}
	for i, p := range pages {
		ct += override(fmt.Sprintf("/ppt/slides/slide%d.xml", i+1), ctPrefix+"presentationml.slide+xml")
		if len(p.notes) > 0 {
			ct += override(fmt.Sprintf("/ppt/notesSlides/notesSlide%d.xml", i+1), ctPrefix+"presentationml.notesSlide+xml")
		}
	}
	ct += `</Types>`
	add("[Content_Types].xml", ct)
	add("_rels/.rels", rels(
		[3]string{"rId1", relNS + "officeDocument", "ppt/presentation.xml"},
		[3]string{"rId2", "http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties", "docProps/core.xml"},
		[3]string{"rId3", relNS + "extended-properties", "docProps/app.xml"}))
	add("docProps/core.xml", fmt.Sprintf(xmlHead+`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><dc:title>%s</dc:title><dc:creator>Synus</dc:creator></cp:coreProperties>`, xmlEscape(title)))
	add("docProps/app.xml", fmt.Sprintf(xmlHead+`<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties"><Application>Synus</Application><Slides>%d</Slides></Properties>`, len(pages)))

	// presentation.xml
	var pres strings.Builder
	pres.WriteString(xmlHead + `<p:presentation ` + nsA + ` saveSubsetFonts="1"><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst>`)
	presRels := [][3]string{{"rId1", relNS + "slideMaster", "slideMasters/slideMaster1.xml"}}
	next := 2
	if hasNotes {
		fmt.Fprintf(&pres, `<p:notesMasterIdLst><p:notesMasterId r:id="rId%d"/></p:notesMasterIdLst>`, next)
		presRels = append(presRels, [3]string{fmt.Sprintf("rId%d", next), relNS + "notesMaster", "notesMasters/notesMaster1.xml"})
		next++
	}
	pres.WriteString(`<p:sldIdLst>`)
	for i := range pages {
		fmt.Fprintf(&pres, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, next)
		presRels = append(presRels, [3]string{fmt.Sprintf("rId%d", next), relNS + "slide", fmt.Sprintf("slides/slide%d.xml", i+1)})
		next++
	}
	fmt.Fprintf(&pres, `</p:sldIdLst><p:sldSz cx="%d" cy="%d"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`, emuW, emuH)
	for _, x := range [][2]string{
		{"presProps.xml", relNS + "presProps"}, {"viewProps.xml", relNS + "viewProps"},
		{"theme/theme1.xml", relNS + "theme"}, {"tableStyles.xml", relNS + "tableStyles"},
	} {
		presRels = append(presRels, [3]string{fmt.Sprintf("rId%d", next), x[1], x[0]})
		next++
	}
	add("ppt/presentation.xml", pres.String())
	add("ppt/_rels/presentation.xml.rels", rels(presRels...))
	add("ppt/presProps.xml", xmlHead+`<p:presentationPr `+nsA+`/>`)
	add("ppt/viewProps.xml", xmlHead+`<p:viewPr `+nsA+`><p:normalViewPr><p:restoredLeft sz="15620"/><p:restoredTop sz="94660"/></p:normalViewPr><p:gridSpacing cx="76200" cy="76200"/></p:viewPr>`)
	add("ppt/tableStyles.xml", xmlHead+`<a:tblStyleLst xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" def="{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}"/>`)
	add("ppt/theme/theme1.xml", pptxTheme("Synus"))
	add("ppt/slideMasters/slideMaster1.xml", pptxMaster())
	add("ppt/slideMasters/_rels/slideMaster1.xml.rels", rels(
		[3]string{"rId1", relNS + "slideLayout", "../slideLayouts/slideLayout1.xml"},
		[3]string{"rId2", relNS + "slideLayout", "../slideLayouts/slideLayout2.xml"},
		[3]string{"rId3", relNS + "theme", "../theme/theme1.xml"}))
	add("ppt/slideLayouts/slideLayout1.xml", pptxLayoutTitle())
	add("ppt/slideLayouts/slideLayout2.xml", pptxLayoutContent())
	for i := 1; i <= 2; i++ {
		add(fmt.Sprintf("ppt/slideLayouts/_rels/slideLayout%d.xml.rels", i), rels([3]string{"rId1", relNS + "slideMaster", "../slideMasters/slideMaster1.xml"}))
	}
	if hasNotes {
		add("ppt/notesMasters/notesMaster1.xml", pptxNotesMaster())
		add("ppt/notesMasters/_rels/notesMaster1.xml.rels", rels([3]string{"rId1", relNS + "theme", "../theme/theme2.xml"}))
		add("ppt/theme/theme2.xml", pptxTheme("Synus Notes"))
	}
	for i, p := range pages {
		n := i + 1
		add(fmt.Sprintf("ppt/slides/slide%d.xml", n), slideXML(p))
		rl := [][3]string{{"rId1", relNS + "slideLayout", fmt.Sprintf("../slideLayouts/slideLayout%d.xml", p.layout)}}
		if len(p.notes) > 0 {
			rl = append(rl, [3]string{"rId2", relNS + "notesSlide", fmt.Sprintf("../notesSlides/notesSlide%d.xml", n)})
			add(fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", n), notesXML(p.notes))
			add(fmt.Sprintf("ppt/notesSlides/_rels/notesSlide%d.xml.rels", n), rels(
				[3]string{"rId1", relNS + "notesMaster", "../notesMasters/notesMaster1.xml"},
				[3]string{"rId2", relNS + "slide", fmt.Sprintf("../slides/slide%d.xml", n)}))
		}
		add(fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", n), rels(rl...))
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := zw.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func pptxTheme(name string) string {
	fill := `<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`
	ln := func(w int) string {
		return fmt.Sprintf(`<a:ln w="%d" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/></a:ln>`, w)
	}
	return xmlHead + `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="` + name + `"><a:themeElements>` +
		`<a:clrScheme name="Synus"><a:dk1><a:srgbClr val="111827"/></a:dk1><a:lt1><a:srgbClr val="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="1E3A5F"/></a:dk2><a:lt2><a:srgbClr val="F3F4F6"/></a:lt2>` +
		`<a:accent1><a:srgbClr val="2563EB"/></a:accent1><a:accent2><a:srgbClr val="0EA5E9"/></a:accent2><a:accent3><a:srgbClr val="10B981"/></a:accent3><a:accent4><a:srgbClr val="F59E0B"/></a:accent4><a:accent5><a:srgbClr val="EF4444"/></a:accent5><a:accent6><a:srgbClr val="8B5CF6"/></a:accent6>` +
		`<a:hlink><a:srgbClr val="2563EB"/></a:hlink><a:folHlink><a:srgbClr val="7C3AED"/></a:folHlink></a:clrScheme>` +
		`<a:fontScheme name="Synus"><a:majorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:majorFont><a:minorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:minorFont></a:fontScheme>` +
		`<a:fmtScheme name="Synus"><a:fillStyleLst>` + fill + fill + fill + `</a:fillStyleLst><a:lnStyleLst>` + ln(6350) + ln(12700) + ln(19050) + `</a:lnStyleLst>` +
		`<a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst>` +
		`<a:bgFillStyleLst>` + fill + fill + fill + `</a:bgFillStyleLst></a:fmtScheme></a:themeElements><a:objectDefaults/><a:extraClrSchemeLst/></a:theme>`
}

func lvlStyle(tag string, marL, indent, sz int, bullet bool) string {
	bu := `<a:buNone/>`
	if bullet {
		bu = `<a:buFont typeface="Arial"/><a:buChar char="&#8226;"/>`
	}
	return fmt.Sprintf(`<a:%s marL="%d" indent="%d" algn="l" defTabSz="914400" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:spcBef><a:spcPct val="0"/></a:spcBef>%s<a:defRPr sz="%d" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:%s>`,
		tag, marL, indent, bu, sz*100, tag)
}

const titleLvl = `<a:lvl1pPr algn="l" defTabSz="914400" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:spcBef><a:spcPct val="0"/></a:spcBef><a:buNone/><a:defRPr sz="3600" b="1" kern="1200"><a:solidFill><a:schemeClr val="tx2"/></a:solidFill><a:latin typeface="+mj-lt"/><a:ea typeface="+mj-ea"/><a:cs typeface="+mj-cs"/></a:defRPr></a:lvl1pPr>`

const clrMap = `<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`

func pptxMaster() string {
	var body, other strings.Builder
	for i := 1; i <= 5; i++ {
		body.WriteString(lvlStyle(fmt.Sprintf("lvl%dpPr", i), 342900*i, -342900, 28-2*(i-1), true))
		other.WriteString(lvlStyle(fmt.Sprintf("lvl%dpPr", i), 457200*(i-1), 0, 18, false))
	}
	return xmlHead + `<p:sldMaster ` + nsA + `><p:cSld><p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg>` + spTreeHead +
		fmt.Sprintf(`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Title Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:spPr>%s<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr vert="horz" lIns="91440" tIns="45720" rIns="91440" bIns="45720" rtlCol="0" anchor="ctr"><a:normAutofit/></a:bodyPr><a:lstStyle/><a:p><a:r><a:rPr lang="en-US"/><a:t>Click to edit Master title style</a:t></a:r></a:p></p:txBody></p:sp>`, spXfrm(marginX, titleY, contentW, titleH)) +
		fmt.Sprintf(`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Text Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr><p:spPr>%s<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr vert="horz" lIns="91440" tIns="45720" rIns="91440" bIns="45720" rtlCol="0"><a:normAutofit/></a:bodyPr><a:lstStyle/><a:p><a:pPr lvl="0"/><a:r><a:rPr lang="en-US"/><a:t>Click to edit Master text styles</a:t></a:r></a:p></p:txBody></p:sp>`, spXfrm(marginX, bodyTopT, contentW, bodyBottom-bodyTopT)) +
		// accent bar along the top edge
		fmt.Sprintf(`<p:sp><p:nvSpPr><p:cNvPr id="4" name="Accent Bar"/><p:cNvSpPr/><p:nvPr userDrawn="1"/></p:nvSpPr><p:spPr>%s<a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:solidFill><a:schemeClr val="accent1"/></a:solidFill><a:ln><a:noFill/></a:ln></p:spPr><p:txBody><a:bodyPr rtlCol="0" anchor="ctr"/><a:lstStyle/><a:p><a:endParaRPr lang="en-US"/></a:p></p:txBody></p:sp>`, spXfrm(0, 0, emuW, 110000)) +
		`</p:spTree></p:cSld>` + clrMap +
		`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/><p:sldLayoutId id="2147483650" r:id="rId2"/></p:sldLayoutIdLst>` +
		`<p:txStyles><p:titleStyle>` + titleLvl + `</p:titleStyle><p:bodyStyle>` + body.String() + `</p:bodyStyle><p:otherStyle>` + other.String() + `</p:otherStyle></p:txStyles></p:sldMaster>`
}

func layoutHead(name, typ string) string {
	return xmlHead + `<p:sldLayout ` + nsA + ` type="` + typ + `" preserve="1"><p:cSld name="` + name + `">`
}

func pptxLayoutTitle() string {
	white := func(sz int, b string) string {
		return fmt.Sprintf(`<a:lstStyle><a:lvl1pPr marL="0" indent="0" algn="l"><a:buNone/><a:defRPr sz="%d"%s><a:solidFill><a:schemeClr val="bg1"/></a:solidFill></a:defRPr></a:lvl1pPr></a:lstStyle>`, sz*100, b)
	}
	return layoutHead("Title Slide", "title") + `<p:bg><p:bgPr><a:solidFill><a:schemeClr val="tx2"/></a:solidFill><a:effectLst/></p:bgPr></p:bg>` + spTreeHead +
		`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Title 1"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="ctrTitle"/></p:nvPr></p:nvSpPr><p:spPr>` + spXfrm(marginX, 2000000, contentW, 1500000) + `</p:spPr><p:txBody><a:bodyPr anchor="b"><a:normAutofit/></a:bodyPr>` + white(48, ` b="1"`) + `<a:p><a:r><a:rPr lang="en-US"/><a:t>Click to edit Master title style</a:t></a:r></a:p></p:txBody></p:sp>` +
		`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Subtitle 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="subTitle" idx="1"/></p:nvPr></p:nvSpPr><p:spPr>` + spXfrm(marginX, 3700000, contentW, 1600000) + `</p:spPr><p:txBody><a:bodyPr><a:normAutofit/></a:bodyPr>` + white(24, "") + `<a:p><a:r><a:rPr lang="en-US"/><a:t>Click to edit Master subtitle style</a:t></a:r></a:p></p:txBody></p:sp>` +
		`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sldLayout>`
}

func pptxLayoutContent() string {
	return layoutHead("Title and Content", "obj") + spTreeHead +
		`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Title 1"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:rPr lang="en-US"/><a:t>Click to edit Master title style</a:t></a:r></a:p></p:txBody></p:sp>` +
		`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Content Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph idx="1"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:pPr lvl="0"/><a:r><a:rPr lang="en-US"/><a:t>Click to edit Master text styles</a:t></a:r></a:p></p:txBody></p:sp>` +
		`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sldLayout>`
}

func pptxNotesMaster() string {
	return xmlHead + `<p:notesMaster ` + nsA + `><p:cSld><p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg>` + spTreeHead +
		`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Slide Image Placeholder 1"/><p:cNvSpPr><a:spLocks noGrp="1" noRot="1" noChangeAspect="1"/></p:cNvSpPr><p:nvPr><p:ph type="sldImg" idx="2"/></p:nvPr></p:nvSpPr><p:spPr>` + spXfrm(685800, 1143000, 5486400, 3086100) + `<a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/><a:ln w="12700"><a:solidFill><a:prstClr val="black"/></a:solidFill></a:ln></p:spPr></p:sp>` +
		`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Notes Placeholder 2"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="body" sz="quarter" idx="3"/></p:nvPr></p:nvSpPr><p:spPr>` + spXfrm(685800, 4400550, 5486400, 3600450) + `<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr vert="horz" lIns="91440" tIns="45720" rIns="91440" bIns="45720" rtlCol="0"/><a:lstStyle/><a:p><a:pPr lvl="0"/><a:r><a:rPr lang="en-US"/><a:t>Click to edit Master text styles</a:t></a:r></a:p></p:txBody></p:sp>` +
		`</p:spTree></p:cSld>` + clrMap +
		`<p:notesStyle><a:lvl1pPr marL="0" algn="l" defTabSz="914400" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1"><a:defRPr sz="1200" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr></a:lvl1pPr></p:notesStyle></p:notesMaster>`
}
