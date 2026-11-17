package tools

import (
	"bytes"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

func TestPDFFontFallbackEmbedsCJKAndEmoji(t *testing.T) {
	md := "# Title\n\nHello 你好 こんにちは 😀 **bold 世界**\n\n- item 日本語 🎉\n\n| a | b |\n|---|---|\n| 你好 | 😀 |\n\n```\ncode 你好 😀\n```\n"
	out, err := BuildPDF(md, "t")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF")) {
		t.Fatal("not a PDF")
	}
	for _, f := range []string{"notocjk", "notoemoji"} {
		if !bytes.Contains(out, []byte(f)) {
			t.Errorf("font %s not embedded", f)
		}
	}
	if len(out) > 8<<20 {
		t.Errorf("pdf unexpectedly large: %d", len(out))
	}
}

func TestPDFFontSplitNoQuestionMarks(t *testing.T) {
	p := newPDFFonts(fpdf.New("P", "mm", "A4", ""))
	segs := p.split("Hello 你好 こんにちは 😀")
	var all strings.Builder
	faces := map[*pdfFace]bool{}
	for _, s := range segs {
		all.WriteString(s.text)
		faces[s.face] = true
	}
	want := "Hello 你好 こんにちは " + string(rune(0xE600)) // emoji is remapped into the PUA for fpdf
	if all.String() != want {
		t.Errorf("text changed: %q", all.String())
	}
	if strings.Contains(all.String(), "?") {
		t.Error("contains ?")
	}
	if !faces[faceSans] || !faces[faceCJK] || !faces[faceEmoji] {
		t.Errorf("expected sans+cjk+emoji segments, got %v", faces)
	}
	// A character no font has becomes a visible placeholder, not "?".
	if got := p.split("a\U0001F9FF\U000F0000b"); strings.Contains(got[0].text, "?") {
		t.Errorf("placeholder should not be ?: %q", got[0].text)
	}
}
