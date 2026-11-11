package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/files"
)

func zipOf(t testing.TB, entries ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, e[1])
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readZip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
	}
	return out
}

func regexpAll(s, expr string) []string {
	var out []string
	for _, m := range regexp.MustCompile(expr).FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

const deckMD = `# Quarterly Review
Prepared for the board

---

# Highlights
- Revenue **up 12%** year on year
- *Churn* fell to 2.1%
  - Enterprise churn was 0.8%
- Launched 3 new regions

1. First
2. Second

Notes: Mention the Q3 launch.

Remind everyone about the offsite.

---

## Numbers
| Region | Revenue | Growth |
|---|---|---|
| EMEA | 4.1M | 12% |
| APAC | 3.2M | 18% |

---
Plain slide without title & <special> "chars"
`

func TestBuildPPTXStructure(t *testing.T) {
	data, err := BuildPPTX(deckMD, "Deck")
	if err != nil {
		t.Fatal(err)
	}
	parts := readZip(t, data)

	// Every part is well-formed XML.
	for name, body := range parts {
		dec := xml.NewDecoder(strings.NewReader(body))
		for {
			if _, err := dec.Token(); err != nil {
				if err != io.EOF {
					t.Errorf("%s: %v", name, err)
				}
				break
			}
		}
	}

	// Content types: every part is covered, and every override has a part.
	ct := parts["[Content_Types].xml"]
	for name := range parts {
		if name == "[Content_Types].xml" || strings.HasSuffix(name, ".rels") {
			continue
		}
		if !strings.Contains(ct, `PartName="/`+name+`"`) {
			t.Errorf("no content type override for %s", name)
		}
	}
	for _, m := range regexpAll(ct, `PartName="/([^"]+)"`) {
		if _, ok := parts[m]; !ok {
			t.Errorf("content type override for missing part %s", m)
		}
	}

	// Relationships point at existing parts.
	for name, body := range parts {
		if !strings.HasSuffix(name, ".rels") {
			continue
		}
		owner := strings.TrimSuffix(strings.Replace(name, "_rels/", "", 1), ".rels")
		for _, target := range regexpAll(body, `Target="([^"]+)"`) {
			if p := resolve(owner, target); parts[p] == "" {
				t.Errorf("%s: target %s (%s) missing", name, target, p)
			}
		}
	}

	pres := parts["ppt/presentation.xml"]
	if !strings.Contains(pres, `cx="12192000" cy="6858000"`) {
		t.Error("not 16:9")
	}
	if n := strings.Count(pres, "<p:sldId "); n != 4 {
		t.Errorf("slides = %d, want 4", n)
	}
	if !strings.Contains(pres, "notesMasterIdLst") {
		t.Error("notes master not referenced")
	}
	s1, s2, s3, s4 := parts["ppt/slides/slide1.xml"], parts["ppt/slides/slide2.xml"], parts["ppt/slides/slide3.xml"], parts["ppt/slides/slide4.xml"]
	if !strings.Contains(s1, `type="ctrTitle"`) || !strings.Contains(s1, "Prepared for the board") || !strings.Contains(parts["ppt/slides/_rels/slide1.xml.rels"], "slideLayout1.xml") {
		t.Errorf("slide 1 is not a title slide: %s", s1)
	}
	for _, want := range []string{">Highlights<", `b="1"`, `i="1"`, "<a:buChar", "<a:buAutoNum", "Enterprise churn", `lvl="1"`} {
		if !strings.Contains(s2, want) {
			t.Errorf("slide 2 lacks %q", want)
		}
	}
	if !strings.Contains(parts["ppt/slides/_rels/slide2.xml.rels"], "notesSlide2.xml") {
		t.Error("slide 2 has no notes relationship")
	}
	notes := parts["ppt/notesSlides/notesSlide2.xml"]
	if !strings.Contains(notes, "Mention the Q3 launch.") || !strings.Contains(notes, "Remind everyone") {
		t.Errorf("notes = %s", notes)
	}
	if !strings.Contains(s3, "<a:tbl>") || !strings.Contains(s3, ">EMEA<") || !strings.Contains(s3, ">Numbers<") {
		t.Errorf("slide 3 lacks table/title: %s", s3)
	}
	if !strings.Contains(s4, "&lt;special&gt;") || strings.Contains(s4, `type="title"`) {
		t.Errorf("slide 4: %s", s4)
	}
	for n, s := range map[string]string{"1": s1, "2": s2, "3": s3, "4": s4} {
		seen := map[string]bool{}
		for _, id := range regexpAll(s, `<p:cNvPr id="(\d+)"`) {
			if seen[id] {
				t.Errorf("slide %s: duplicate shape id %s", n, id)
			}
			seen[id] = true
		}
	}
}

func TestPPTXRoundTrip(t *testing.T) {
	data, err := BuildPPTX(deckMD, "Deck")
	if err != nil {
		t.Fatal(err)
	}
	txt, err := ExtractText(context.Background(), "deck.pptx", "", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--- Slide 1 ---", "Quarterly Review", "Revenue up 12% year on year", "Enterprise churn was 0.8%",
		"--- Slide 3 ---", "EMEA | 4.1M | 12%", "Notes: Mention the Q3 launch."} {
		if !strings.Contains(txt, want) {
			t.Errorf("extracted text lacks %q:\n%s", want, txt)
		}
	}
	if strings.Index(txt, "Slide 2") > strings.Index(txt, "Slide 3") {
		t.Error("slides out of order")
	}
}

func TestPPTXOverflowContinues(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# Long\n\nintro\n\n---\n\n# Items\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "- item number %d with some words to take space\n", i)
	}
	data, err := BuildPPTX(sb.String(), "t")
	if err != nil {
		t.Fatal(err)
	}
	parts := readZip(t, data)
	slides := 0
	for n := range parts {
		if strings.HasPrefix(n, "ppt/slides/slide") {
			slides++
		}
	}
	if slides < 3 {
		t.Errorf("expected the long list to continue on more slides, got %d slides", slides)
	}
	if !strings.Contains(parts["ppt/slides/slide3.xml"], "(cont.)") {
		t.Error("continuation slide not marked")
	}
}

func TestPPTXEmptyAndLimits(t *testing.T) {
	if _, err := BuildPPTX("   \n\n", "t"); err == nil {
		t.Error("empty deck must fail")
	}
	if _, err := BuildPPTX(strings.Repeat("# s\n", maxSlides+1), "t"); err == nil {
		t.Error("too many slides must fail")
	}
	if _, err := BuildPPTX("just a paragraph", "t"); err != nil {
		t.Error(err)
	}
	r, err := RenderFile("pptx", "My Deck.PPTX", "# Hi\n- a")
	if err != nil || r.Name != "My Deck.pptx" || !strings.Contains(r.Mime, "presentationml") {
		t.Errorf("render = %+v, %v", r, err)
	}
}

func TestTextKinds(t *testing.T) {
	r, err := RenderFile("json", "d.json", `{"a":[1,2],"b":"x"}`)
	if err != nil || !strings.Contains(string(r.Data), "\n  \"a\"") || r.Mime != "application/json" {
		t.Errorf("json: %v %q", err, r.Data)
	}
	if _, err := RenderFile("json", "d.json", "{\"a\":\n 1,}"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("bad json err = %v", err)
	}
	if r, err := RenderFile("yaml", "c.yml", "a: 1\nb:\n  - x\n"); err != nil || r.Name != "c.yaml" || string(r.Data) != "a: 1\nb:\n  - x\n" {
		t.Errorf("yaml: %v %+v", err, r)
	}
	if _, err := RenderFile("xml", "d.xml", `<?xml version="1.0"?><a><b>1</b></a>`); err != nil {
		t.Errorf("xml: %v", err)
	}
	for _, bad := range []string{"<a><b></a>", "<a/><b/>", "plain", "<a>&bogus;</a>"} {
		if _, err := RenderFile("xml", "d.xml", bad); err == nil {
			t.Errorf("xml %q must fail", bad)
		}
	}
	r, err = RenderFile("svg", "i.svg", `<svg width="10" height="10"><circle r="4"/></svg>`)
	if err != nil || !strings.Contains(string(r.Data), `xmlns="http://www.w3.org/2000/svg"`) || r.Mime != "image/svg+xml" {
		t.Errorf("svg: %v %q", err, r.Data)
	}
	for _, bad := range []string{`<svg><script>alert(1)</script></svg>`, `<svg onload="x()"></svg>`, `<html></html>`, `<svg><foreignObject/></svg>`} {
		if _, err := RenderFile("svg", "i.svg", bad); err == nil {
			t.Errorf("svg %q must fail", bad)
		}
	}
}

// ---- extraction ----

func extract(t *testing.T, name, mime string, data []byte) string {
	t.Helper()
	got, err := ExtractText(context.Background(), name, mime, data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return got
}

func TestExtractTextLike(t *testing.T) {
	for name, in := range map[string]string{
		"a.json": `{"k": "v"}`, "a.yaml": "k: v\n", "a.toml": "[t]\nk = 'v'\n", "a.ini": "[s]\nk=v\n", "a.log": "2026 INFO started\n",
		"main.go": "package main\n", "x.py": "print('é')\n", "noext": "just some text, nothing special\n",
	} {
		if got := extract(t, name, "application/octet-stream", []byte(in)); got != in {
			t.Errorf("%s = %q, want as-is", name, got)
		}
	}
	if got := extract(t, "file", "application/json", []byte("\xef\xbb\xbf{}")); got != "{}" {
		t.Errorf("bom: %q", got)
	}
	u16 := []byte{0xff, 0xfe, 'h', 0, 'i', 0}
	if got := extract(t, "w.txt", "text/plain", u16); got != "hi" {
		t.Errorf("utf16 = %q", got)
	}
	big := strings.Repeat("a", 3*maxTextBytes)
	if got := extract(t, "big.log", "", []byte(big)); len(got) != maxTextBytes {
		t.Errorf("cap = %d", len(got))
	}
	_, err := ExtractText(context.Background(), "x.bin", "application/octet-stream", []byte{1, 2, 0, 3, 4, 0xff, 0xfe, 0, 0})
	if err == nil || !strings.Contains(err.Error(), "supported") {
		t.Errorf("binary err = %v", err)
	}
}

func TestExtractImageMarker(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	for _, c := range []struct{ name, mime string }{{"a.png", "image/png"}, {"photo", "image/jpeg"}, {"x.webp", ""}, {"noext", ""}} {
		_, err := ExtractText(context.Background(), c.name, c.mime, png)
		if !errors.Is(err, ErrIsImage) {
			t.Errorf("%s/%s err = %v", c.name, c.mime, err)
		}
	}
	if got := extract(t, "a.svg", "image/svg+xml", []byte("<svg/>")); got != "<svg/>" {
		t.Errorf("svg = %q", got)
	}
	fs := files.NewFS(t.TempDir())
	set := &Set{Files: fs}
	f, err := fs.Put(context.Background(), files.File{UserID: "u", Name: "p.png", Mime: "image/png"}, png)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"file_id": f.ID})
	if _, err := set.Call(context.Background(), Env{UserID: "u"}, "read_file", args); !errors.Is(err, ErrIsImage) || !strings.Contains(err.Error(), "image") {
		t.Errorf("read_file image err = %v", err)
	}
}

func TestExtractHTMLRTFEML(t *testing.T) {
	h := extract(t, "p.html", "text/html", []byte("<html><head><title>T</title><style>x{}</style></head><body><h1>Head</h1><p>Hello <b>world</b></p><script>bad()</script></body></html>"))
	if !strings.Contains(h, "Hello world") || strings.Contains(h, "bad()") || strings.Contains(h, "x{}") {
		t.Errorf("html = %q", h)
	}

	rtf := `{\rtf1\ansi\deff0{\fonttbl{\f0 Times;}}{\colortbl;\red255;}{\*\generator Foo;}\pard Hello \b bold\b0  world\par Caf\'e9 \u8364? done\tab x\par {\pict deadbeef}End}`
	got := extract(t, "a.rtf", "application/rtf", []byte(rtf))
	for _, want := range []string{"Hello bold world", "Café € done\tx", "End"} {
		if !strings.Contains(got, want) {
			t.Errorf("rtf lacks %q: %q", want, got)
		}
	}
	for _, bad := range []string{"Times", "deadbeef", "Foo", "generator"} {
		if strings.Contains(got, bad) {
			t.Errorf("rtf leaked %q: %q", bad, got)
		}
	}
	if got := extract(t, "noname", "", []byte(`{\rtf1 Hi\par}`)); got != "Hi" {
		t.Errorf("rtf sniff = %q", got)
	}

	eml := "From: =?UTF-8?B?w4lsw6g=?= <a@x.org>\r\nTo: b@x.org\r\nSubject: =?UTF-8?Q?Caf=C3=A9?= menu\r\nDate: Mon, 2 Jan 2026 10:00:00 +0000\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"B\"\r\n\r\n--B\r\nContent-Type: multipart/alternative; boundary=\"A\"\r\n\r\n" +
		"--A\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nHello =E2=82=AC world\r\n" +
		"--A\r\nContent-Type: text/html\r\n\r\n<p>HTML version</p>\r\n--A--\r\n" +
		"--B\r\nContent-Type: application/pdf; name=\"inv.pdf\"\r\nContent-Disposition: attachment; filename=\"inv.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 fake")) + "\r\n--B--\r\n"
	got = extract(t, "m.eml", "message/rfc822", []byte(eml))
	for _, want := range []string{"From: Élè", "Subject: Café menu", "To: b@x.org", "Hello € world", "Attachments: inv.pdf"} {
		if !strings.Contains(got, want) {
			t.Errorf("eml lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "HTML version") || strings.Contains(got, "fake") {
		t.Errorf("eml should prefer plain text and not dump attachments:\n%s", got)
	}
	got = extract(t, "h.eml", "", []byte("Subject: x\r\nContent-Type: text/html\r\nContent-Transfer-Encoding: base64\r\n\r\n"+base64.StdEncoding.EncodeToString([]byte("<b>bold</b> text"))))
	if !strings.Contains(got, "bold text") {
		t.Errorf("html eml = %q", got)
	}
}

func TestExtractZipFormats(t *testing.T) {
	odt := zipOf(t,
		[2]string{"mimetype", "application/vnd.oasis.opendocument.text"},
		[2]string{"content.xml", `<?xml version="1.0"?><office:document-content xmlns:office="urn:o" xmlns:text="urn:t" xmlns:table="urn:tb"><office:body><office:text>
<text:h>Title</text:h>
<text:p>Hello<text:s text:c="2"/>world<text:tab/>x</text:p>
<text:list><text:list-item><text:p>one</text:p></text:list-item></text:list>
<table:table table:name="T"><table:table-row><table:table-cell><text:p>a</text:p></table:table-cell><table:table-cell><text:p>b</text:p></table:table-cell></table:table-row></table:table>
</office:text></office:body></office:document-content>`})
	got := extract(t, "d.odt", "application/vnd.oasis.opendocument.text", odt)
	for _, want := range []string{"Title\n", "Hello  world\tx", "- one", "a\tb"} {
		if !strings.Contains(got, want) {
			t.Errorf("odt lacks %q: %q", want, got)
		}
	}
	odp := zipOf(t, [2]string{"content.xml", `<office:document-content xmlns:office="urn:o" xmlns:text="urn:t" xmlns:draw="urn:d" xmlns:presentation="urn:p"><office:body><office:presentation>
<draw:page><text:p>Slide one</text:p><presentation:notes><text:p>say hi</text:p></presentation:notes></draw:page>
<draw:page><text:p>Slide two</text:p></draw:page></office:presentation></office:body></office:document-content>`})
	got = extract(t, "d.odp", "", odp)
	for _, want := range []string{"--- Slide 1 ---", "Slide one", "Notes: say hi", "--- Slide 2 ---"} {
		if !strings.Contains(got, want) {
			t.Errorf("odp lacks %q: %q", want, got)
		}
	}
	// ODS: huge repeat counts must not expand.
	ods := zipOf(t, [2]string{"content.xml", `<office:document-content xmlns:office="urn:o" xmlns:text="urn:t" xmlns:table="urn:tb"><office:body><office:spreadsheet>
<table:table table:name="S"><table:table-row table:number-rows-repeated="1000000"><table:table-cell table:number-columns-repeated="1000000"><text:p>v</text:p></table:table-cell></table:table-row></table:table></office:spreadsheet></office:body></office:document-content>`})
	got = extract(t, "d.ods", "", ods)
	if !strings.Contains(got, "v") || len(got) > 100 {
		t.Errorf("ods = %q", got)
	}

	epub := zipOf(t,
		[2]string{"mimetype", "application/epub+zip"},
		[2]string{"META-INF/container.xml", `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`},
		[2]string{"OEBPS/content.opf", `<package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>My Book</dc:title></metadata>
<manifest><item id="c1" href="ch%201.xhtml" media-type="application/xhtml+xml"/><item id="c2" href="ch2.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="c2"/><itemref idref="c1"/></spine></package>`},
		[2]string{"OEBPS/ch 1.xhtml", `<html><body><h1>Chapter One</h1><p>Once upon a time.</p></body></html>`},
		[2]string{"OEBPS/ch2.xhtml", `<html><body><h1>Prologue</h1><p>Before.</p></body></html>`})
	got = extract(t, "b.epub", "application/epub+zip", epub)
	if !strings.Contains(got, "Title: My Book") || !strings.Contains(got, "Once upon a time.") || strings.Index(got, "Prologue") > strings.Index(got, "Chapter One") {
		t.Errorf("epub = %q", got)
	}

	// ZIP listing: nested archives are not opened.
	inner := zipOf(t, [2]string{"deep.txt", "SECRET-NESTED"})
	zp := zipOf(t, [2]string{"a/readme.txt", strings.Repeat("x", 2048)}, [2]string{"b.zip", string(inner)}, [2]string{"ev\x01il.txt", "q"})
	got = extract(t, "pack.zip", "application/zip", zp)
	if !strings.Contains(got, "3 entries") || !strings.Contains(got, "a/readme.txt\t2.0 KB") || !strings.Contains(got, "b.zip\t") || strings.Contains(got, "SECRET-NESTED") || strings.Contains(got, "deep.txt") {
		t.Errorf("zip = %q", got)
	}
	if strings.Contains(got, "\x01") {
		t.Errorf("control characters in entry names must be neutralised: %q", got)
	}
	if got := extract(t, "thing.dat", "application/octet-stream", zp); !strings.Contains(got, "Zip archive") {
		t.Errorf("sniffed zip = %q", got)
	}
}

func TestExtractDOCXViaSandbox(t *testing.T) {
	data, err := BuildDOCX("# Heading\n\nBody text.", "t")
	if err != nil {
		t.Fatal(err)
	}
	if got := extract(t, "a.docx", "", data); !strings.Contains(got, "Body text.") {
		t.Errorf("docx = %q", got)
	}
}

// ---- malicious inputs ----

func TestMaliciousZips(t *testing.T) {
	ctx := context.Background()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("word/document.xml")
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	for n := 0; n < 200<<20; n += len(chunk) {
		_, _ = w.Write(chunk)
	}
	_ = zw.Close()
	data := buf.Bytes()
	if len(data) > 2<<20 {
		t.Fatalf("not a bomb: %d bytes", len(data))
	}
	for _, name := range []string{"a.docx", "a.pptx", "a.odt", "a.epub"} {
		start := time.Now()
		if _, err := ExtractText(ctx, name, "", data); err == nil {
			t.Errorf("%s: zip bomb accepted", name)
		}
		if time.Since(start) > 15*time.Second {
			t.Errorf("%s: bomb took %s", name, time.Since(start))
		}
	}
	// Listing a bomb is safe: nothing is inflated.
	if got := extract(t, "b.zip", "", data); !strings.Contains(got, "200.0 MB") {
		t.Errorf("zip listing of bomb = %q", got)
	}

	var entries [][2]string
	for i := 0; i < officeMaxEntries+10; i++ {
		entries = append(entries, [2]string{fmt.Sprintf("f%d.txt", i), "x"})
	}
	many := zipOf(t, entries...)
	if _, err := ExtractText(ctx, "m.pptx", "", many); err == nil {
		t.Error("zip with too many entries accepted for pptx")
	}
	if got := extract(t, "m.zip", "", many); !strings.Contains(got, "more entries") {
		t.Errorf("listing must be capped: %.200q", got)
	}

	if _, err := ExtractText(ctx, "x.pptx", "", []byte("not a zip file")); err == nil {
		t.Error("garbage pptx accepted")
	}
	if _, err := ExtractText(ctx, "x.pptx", "", zipOf(t, [2]string{"a.txt", "x"})); err == nil {
		t.Error("pptx without slides accepted")
	}
}

func TestDeepNestingStaysBounded(t *testing.T) {
	ctx := context.Background()
	depth := 200000
	rep := func(open, close, inner string) string {
		return strings.Repeat(open, depth) + inner + strings.Repeat(close, depth)
	}
	cases := map[string][]byte{
		"d.pptx": zipOf(t, [2]string{"ppt/slides/slide1.xml", `<p:sld xmlns:a="urn:a" xmlns:p="urn:p">` + rep("<a:x>", "</a:x>", "<a:t>hi</a:t>") + `</p:sld>`}),
		"d.odt":  zipOf(t, [2]string{"content.xml", `<o xmlns:text="urn:t">` + rep("<text:span>", "</text:span>", "<text:p>deep</text:p>") + `</o>`}),
		"d.docx": zipOf(t, [2]string{"word/document.xml", `<w:document xmlns:w="urn:w">` + rep("<w:x>", "</w:x>", "<w:t>hi</w:t>") + `</w:document>`}),
		"d.epub": zipOf(t, [2]string{"a.xhtml", rep("<div>", "</div>", "text")}),
	}
	for name, data := range cases {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = ExtractText(ctx, name, "", data) // an error or text are both fine: no crash, no hang
		}()
		select {
		case <-done:
		case <-time.After(extractTimeout + 10*time.Second):
			t.Errorf("%s: deep nesting hung", name)
		}
	}
	rtf := `{\rtf1 ` + strings.Repeat("{", 100000) + "text" + strings.Repeat("}", 100000) + `}`
	_ = RTFToText([]byte(rtf))
	// The hub is still healthy afterwards.
	if got := extract(t, "ok.pptx", "", mustPPTX(t)); !strings.Contains(got, "Slide 1") {
		t.Errorf("hub unhealthy after hostile input: %q", got)
	}
}

func mustPPTX(t *testing.T) []byte {
	t.Helper()
	d, err := BuildPPTX("# A\n- b", "t")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestOutputCappedAndEntryReadCapped(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`<p:sld xmlns:a="urn:a" xmlns:p="urn:p">`)
	for sb.Len() < 12<<20 {
		sb.WriteString("<a:p><a:r><a:t>repeated words repeated words</a:t></a:r></a:p>")
	}
	sb.WriteString(`</p:sld>`)
	got := extract(t, "big.pptx", "", zipOf(t, [2]string{"ppt/slides/slide1.xml", sb.String()}))
	if len(got) > maxExtractOutput+64 {
		t.Errorf("output not capped: %d", len(got))
	}
	if !strings.Contains(got, "repeated words") {
		t.Error("expected some text")
	}
}

func TestRTFEdgeCases(t *testing.T) {
	for _, in := range []string{``, `{`, `}`, `\`, `{\rtf1 \u`, `{\rtf1 \'`, `{\rtf1 \u99999999999 x}`, `{\rtf1 \par\par\par}`} {
		_ = RTFToText([]byte(in)) // must not panic
	}
	if got := RTFToText([]byte(`{\rtf1 a\~b\emdash c}`)); got != "a b—c" {
		t.Errorf("got %q", got)
	}
}

func TestSpecsMentionFormats(t *testing.T) {
	set := &Set{}
	for _, sp := range set.Specs() {
		switch sp.Name {
		case "create_file":
			for _, k := range []string{"pptx", "json", "yaml", "xml", "svg", "Notes:"} {
				if !strings.Contains(sp.Description+string(sp.Parameters), k) {
					t.Errorf("create_file spec lacks %q", k)
				}
			}
		case "read_file":
			for _, k := range []string{"pptx", "epub", "odt", "rtf", "eml", "zip", "mages"} {
				if !strings.Contains(sp.Description, k) {
					t.Errorf("read_file spec lacks %q", k)
				}
			}
		}
	}
}
