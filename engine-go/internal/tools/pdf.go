package tools

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

const (
	pdfMargin  = 20.0
	pdfBody    = 11.0
	pdfLineH   = 5.8
	fontSans   = "gosans"
	fontMonoFm = "gomono"
)

// pdfSafe maps text to what the embedded Go fonts can show: Latin, Greek,
// Cyrillic and common symbols are kept; emoji, CJK and other scripts become "?".
func pdfSafe(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || (r >= 0x7f && r < 0xa0):
			return -1
		case r == 0x200b || r == 0xfeff || (r >= 0xfe00 && r <= 0xfe0f) || r == 0x200d:
			return -1
		case r >= 0x2600:
			return '?'
		}
		return r
	}, s)
}

// BuildPDF renders Markdown as a PDF using embedded Unicode (Go) fonts.
func BuildPDF(markdown, title string) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("pdf generation failed: %v", r)
		}
	}()
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(pdfMargin, pdfMargin, pdfMargin)
	pdf.SetAutoPageBreak(true, pdfMargin)
	pdf.SetTitle(title, true)
	pdf.SetCreator("Synus", true)
	pdf.AddUTF8FontFromBytes(fontSans, "", goregular.TTF)
	pdf.AddUTF8FontFromBytes(fontSans, "B", gobold.TTF)
	pdf.AddUTF8FontFromBytes(fontSans, "I", goitalic.TTF)
	pdf.AddUTF8FontFromBytes(fontSans, "BI", gobolditalic.TTF)
	pdf.AddUTF8FontFromBytes(fontMonoFm, "", gomono.TTF)
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont(fontSans, "", 8)
		pdf.SetTextColor(120, 120, 120)
		pdf.CellFormat(0, 5, fmt.Sprintf("%d", pdf.PageNo()), "", 0, "C", false, 0, "")
		pdf.SetTextColor(0, 0, 0)
	})
	pdf.AddPage()
	pdf.SetFont(fontSans, "", pdfBody)

	w := &pdfWriter{pdf: pdf}
	for _, b := range parseMarkdown(markdown) {
		w.block(b)
	}
	if err := pdf.Error(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type pdfWriter struct{ pdf *fpdf.Fpdf }

func fontStyle(r Run, forceBold bool) string {
	s := ""
	if r.Bold || forceBold {
		s += "B"
	}
	if r.Italic {
		s += "I"
	}
	return s
}

// runs writes inline text, wrapping at the current margins.
func (w *pdfWriter) runs(runs []Run, size, lineH float64, forceBold bool) {
	for _, r := range runs {
		t := pdfSafe(r.Text)
		if t == "" {
			continue
		}
		if r.Code {
			w.pdf.SetFont(fontMonoFm, "", size-1)
		} else {
			w.pdf.SetFont(fontSans, fontStyle(r, forceBold), size)
		}
		w.pdf.Write(lineH, t)
	}
	w.pdf.SetFont(fontSans, "", size)
}

func (w *pdfWriter) block(b block) {
	pdf := w.pdf
	pdf.SetX(pdfMargin)
	switch b.kind {
	case bHeading:
		sizes := []float64{22, 18, 15, 13, 12, 11}
		sz := sizes[b.level-1]
		pdf.Ln(3)
		// Keep a heading with the text that follows it.
		if _, h := pdf.GetPageSize(); pdf.GetY() > h-pdfMargin-30 {
			pdf.AddPage()
		}
		w.runs(b.runs, sz, sz*0.5, true)
		pdf.Ln(sz*0.5 + 2)
	case bParagraph:
		w.runs(b.runs, pdfBody, pdfLineH, false)
		pdf.Ln(pdfLineH + 2)
	case bQuote:
		pdf.SetLeftMargin(pdfMargin + 8)
		pdf.SetX(pdfMargin + 8)
		pdf.SetTextColor(80, 80, 80)
		for i := range b.runs {
			b.runs[i].Italic = true
		}
		w.runs(b.runs, pdfBody, pdfLineH, false)
		pdf.SetTextColor(0, 0, 0)
		pdf.SetLeftMargin(pdfMargin)
		pdf.Ln(pdfLineH + 2)
	case bBullet, bNumbered:
		indent := 6 + float64(b.level)*6
		marker := "•"
		if b.kind == bNumbered {
			marker = fmt.Sprintf("%d.", b.number)
		}
		pdf.SetLeftMargin(pdfMargin + indent + 5)
		pdf.SetX(pdfMargin + indent)
		pdf.SetFont(fontSans, "", pdfBody)
		pdf.CellFormat(5, pdfLineH, marker, "", 0, "L", false, 0, "")
		pdf.SetX(pdfMargin + indent + 5)
		w.runs(b.runs, pdfBody, pdfLineH, false)
		pdf.SetLeftMargin(pdfMargin)
		pdf.Ln(pdfLineH + 1)
	case bCode:
		pdf.SetFont(fontMonoFm, "", 9)
		pdf.SetFillColor(242, 242, 242)
		for _, line := range strings.Split(pdfSafe(b.code), "\n") {
			pdf.SetX(pdfMargin)
			pdf.MultiCell(0, 4.6, strings.ReplaceAll(line, "\t", "    "), "", "L", true)
		}
		pdf.SetFont(fontSans, "", pdfBody)
		pdf.Ln(3)
	case bRule:
		y := pdf.GetY() + 2
		pdf.SetDrawColor(160, 160, 160)
		pdf.Line(pdfMargin, y, 210-pdfMargin, y)
		pdf.Ln(5)
	case bTable:
		w.table(b)
	}
}

func (w *pdfWriter) table(b block) {
	pdf := w.pdf
	if len(b.cells) == 0 || len(b.cells[0]) == 0 {
		return
	}
	cols := len(b.cells[0])
	pageW, pageH := pdf.GetPageSize()
	colW := (pageW - 2*pdfMargin) / float64(cols)
	const lh, pad = 5.0, 1.2
	for ri, row := range b.cells {
		style := ""
		if ri == 0 {
			style = "B"
		}
		pdf.SetFont(fontSans, style, 10)
		texts := make([]string, cols)
		maxLines := 1
		for ci := 0; ci < cols; ci++ {
			if ci < len(row) {
				texts[ci] = pdfSafe(plain(row[ci]))
			}
			n := len(pdf.SplitText(texts[ci], colW-2*pad))
			if n > maxLines {
				maxLines = n
			}
		}
		h := float64(maxLines)*lh + 2*pad
		if pdf.GetY()+h > pageH-pdfMargin {
			pdf.AddPage()
			pdf.SetFont(fontSans, style, 10)
		}
		x, y := pdfMargin, pdf.GetY()
		for ci := 0; ci < cols; ci++ {
			if ri == 0 {
				pdf.SetFillColor(230, 230, 230)
				pdf.Rect(x, y, colW, h, "FD")
			} else {
				pdf.Rect(x, y, colW, h, "D")
			}
			pdf.SetXY(x+pad, y+pad)
			pdf.MultiCell(colW-2*pad, lh, texts[ci], "", "L", false)
			x += colW
		}
		pdf.SetXY(pdfMargin, y+h)
	}
	pdf.SetFont(fontSans, "", pdfBody)
	pdf.Ln(4)
}
