package tools

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"sync"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

// Fallback fonts (SIL OFL 1.1, licenses next to them in fonts/). They are gzip-compressed
// in the binary and only decompressed when a document actually needs them:
//   - NotoSansSC-subset: Noto Sans CJK SC, Regular, subset to kana, CJK ideographs,
//     CJK/fullwidth punctuation and Hangul (covers Chinese, Japanese, Korean text).
//   - NotoEmoji-bmp: monochrome Noto Emoji. fpdf only indexes glyphs below U+10000, so
//     the font's cmap was rewritten (fontTools) to move U+1F000..U+1FFFF to the private
//     use area at U+E000..U+EFFF; emojiRune applies the same shift to text.
//
//go:embed fonts/NotoSansSC-subset.ttf.gz fonts/NotoEmoji-bmp.ttf.gz fonts/OFL-NotoSansCJK.txt fonts/OFL-NotoEmoji.txt
var pdfFontFS embed.FS

// pdfFace is one font file that can be probed for glyph coverage and registered in a PDF.
type pdfFace struct {
	name string
	load func() []byte
	mapr func(rune) rune // text rune -> rune used in the font's cmap (nil = identity)
	once sync.Once
	ttf  []byte
	sf   *sfnt.Font
}

// emojiRune shifts the emoji planes into the PUA (see the comment on pdfFontFS).
func emojiRune(r rune) rune {
	if r >= 0x1F000 && r <= 0x1FFFF {
		return r - 0x1F000 + 0xE000
	}
	return r
}

func (f *pdfFace) rune(r rune) rune {
	if f.mapr != nil {
		return f.mapr(r)
	}
	return r
}

func (f *pdfFace) font() *sfnt.Font {
	f.once.Do(func() {
		f.ttf = f.load()
		if f.ttf != nil {
			f.sf, _ = sfnt.Parse(f.ttf)
		}
	})
	return f.sf
}

func gunzipEmbedded(path string) func() []byte {
	return func() []byte {
		raw, err := pdfFontFS.ReadFile(path)
		if err != nil {
			return nil
		}
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil
		}
		defer zr.Close()
		b, err := io.ReadAll(zr)
		if err != nil {
			return nil
		}
		return b
	}
}

var (
	faceSans  = &pdfFace{name: fontSans, load: func() []byte { return goregular.TTF }}
	faceCJK   = &pdfFace{name: "notocjk", load: gunzipEmbedded("fonts/NotoSansSC-subset.ttf.gz")}
	faceEmoji = &pdfFace{name: "notoemoji", mapr: emojiRune, load: gunzipEmbedded("fonts/NotoEmoji-bmp.ttf.gz")}
	// Order matters: the first face that has the glyph wins.
	pdfFallbacks = []*pdfFace{faceCJK, faceEmoji}
)

// pdfFonts tracks which fallback fonts a document has registered and probes coverage.
type pdfFonts struct {
	pdf        *fpdf.Fpdf
	buf        sfnt.Buffer
	registered map[*pdfFace]bool
}

func newPDFFonts(pdf *fpdf.Fpdf) *pdfFonts {
	return &pdfFonts{pdf: pdf, registered: map[*pdfFace]bool{}}
}

func (p *pdfFonts) has(f *pdfFace, r rune) bool {
	sf := f.font()
	if sf == nil {
		return false
	}
	g, err := sf.GlyphIndex(&p.buf, f.rune(r))
	return err == nil && g != 0
}

// pick returns the face that renders r: the main sans face if it has the glyph, then
// each fallback. nil means no embedded font covers it.
func (p *pdfFonts) pick(r rune) *pdfFace {
	if r < 0x80 || p.has(faceSans, r) {
		return faceSans
	}
	for _, f := range pdfFallbacks {
		if p.has(f, r) {
			return f
		}
	}
	return nil
}

// use registers a fallback face in the document (once) and returns its family name.
func (p *pdfFonts) use(f *pdfFace) string {
	if f == faceSans {
		return fontSans
	}
	if !p.registered[f] {
		p.pdf.AddUTF8FontFromBytes(f.name, "", f.ttf)
		p.registered[f] = true
	}
	return f.name
}

// placeholder is drawn for a character no embedded font has (instead of "?").
func (p *pdfFonts) placeholder() rune {
	if p.has(faceSans, '□') {
		return '□'
	}
	return '?'
}

type fontSeg struct {
	face *pdfFace // faceSans means "the normal font for this run"
	text string
}

// split cuts s into segments, each renderable with a single font. Characters no font
// has become a visible placeholder.
func (p *pdfFonts) split(s string) []fontSeg {
	var segs []fontSeg
	var cur []rune
	var curFace *pdfFace
	flush := func() {
		if len(cur) > 0 {
			segs = append(segs, fontSeg{curFace, string(cur)})
			cur = cur[:0]
		}
	}
	for _, r := range s {
		f := p.pick(r)
		if f == nil {
			f, r = faceSans, p.placeholder()
		}
		// Whitespace and ASCII punctuation stay in the current segment's font so a
		// space between CJK characters doesn't switch fonts.
		if (r == ' ' || r == '\n' || r == '\t') && curFace != nil {
			cur = append(cur, r)
			continue
		}
		if f != curFace {
			flush()
			curFace = f
		}
		cur = append(cur, f.rune(r))
	}
	flush()
	return segs
}

// whole returns text for contexts that need one font (table cells, code lines) and the
// family to use: sans when every character is covered by it, otherwise the first
// fallback face that covers the most characters; the rest become placeholders.
func (p *pdfFonts) whole(s string) (string, string) {
	need := map[*pdfFace]int{}
	for _, r := range s {
		if f := p.pick(r); f != nil && f != faceSans {
			need[f]++
		}
	}
	if len(need) == 0 {
		return p.fixMissing(s, faceSans), fontSans
	}
	best := pdfFallbacks[0]
	bn := -1
	for _, f := range pdfFallbacks {
		if need[f] > bn {
			best, bn = f, need[f]
		}
	}
	return p.fixMissing(s, best), p.use(best)
}

// fixMissing swaps characters that face lacks for the placeholder (or a lookalike
// the face has).
func (p *pdfFonts) fixMissing(s string, face *pdfFace) string {
	out := make([]rune, 0, len(s))
	ph := p.placeholder()
	for _, r := range s {
		if r == '\n' || r == '\t' || r == ' ' || p.has(face, r) {
			out = append(out, face.rune(r))
		} else if p.has(face, ph) {
			out = append(out, ph)
		} else {
			out = append(out, '?')
		}
	}
	return string(out)
}
