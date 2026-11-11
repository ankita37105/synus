package tools

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

// ---- crafted PDFs ----

// classicPDF builds a PDF with a classic xref table; objs[i] is object i+1.
func classicPDF(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<</Size %d /Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// xrefEntry is one W[1 2 1] cross-reference stream row.
type xrefEntry struct{ typ, f2, f3 int }

// xrefStreamPDF writes the given extra objects (number -> body) and then the
// xref stream as object xrefNum, whose rows come from rows(offsets).
func xrefStreamPDF(xrefNum int, extra map[int]string, order []int, rows func(map[int]int) []xrefEntry) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.5\n")
	offs := map[int]int{}
	for _, n := range order {
		offs[n] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", n, extra[n])
	}
	offs[xrefNum] = b.Len()
	var data bytes.Buffer
	es := rows(offs)
	for _, e := range es {
		data.Write([]byte{byte(e.typ), byte(e.f2 >> 8), byte(e.f2), byte(e.f3)})
	}
	fmt.Fprintf(&b, "%d 0 obj\n<</Type/XRef/Size %d/W[1 2 1]/Root 1 0 R/Length %d>>\nstream\n", xrefNum, len(es), data.Len())
	b.Write(data.Bytes())
	fmt.Fprintf(&b, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", offs[xrefNum])
	return b.Bytes()
}

func withExtractTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := extractTimeout
	extractTimeout = d
	t.Cleanup(func() { extractTimeout = old })
}

// mustFailFast runs ExtractPDF and requires an error within limit. Reaching
// the assertion at all proves the hub (test) process survived.
func mustFailFast(t *testing.T, data []byte, limit time.Duration) error {
	t.Helper()
	start := time.Now()
	_, err := ExtractPDF(context.Background(), data)
	if err == nil {
		t.Fatal("hostile PDF must not extract")
	}
	if el := time.Since(start); el > limit {
		t.Fatalf("took %s (limit %s)", el, limit)
	}
	return err
}

// The CRITICAL finding: an object-stream entry that names its own object as
// the containing stream recurses until Go's stack limit, a fatal error that
// recover() cannot catch. In the worker it only kills the worker.
func TestExtractPDFSelfReferencingObjStmDoesNotCrash(t *testing.T) {
	data := xrefStreamPDF(2, nil, nil, func(offs map[int]int) []xrefEntry {
		return []xrefEntry{{0, 0, 0}, {2, 1, 0}, {1, offs[2], 0}} // obj 1 lives in stream obj 1
	})
	err := mustFailFast(t, data, 15*time.Second)
	if !strings.Contains(err.Error(), "PDF") {
		t.Errorf("err = %v", err)
	}
	// Two-object cycle: 1 in stream 3, 3 in stream 1.
	data = xrefStreamPDF(2, nil, nil, func(offs map[int]int) []xrefEntry {
		return []xrefEntry{{0, 0, 0}, {2, 3, 0}, {1, offs[2], 0}, {2, 1, 0}}
	})
	mustFailFast(t, data, 15*time.Second)
}

// An object stream whose /Extends points at itself spins forever upstream.
func TestExtractPDFSelfExtendingObjStmTimesOut(t *testing.T) {
	withExtractTimeout(t, 2*time.Second)
	objstm := "<</Type/ObjStm/N 1/First 4/Extends 3 0 R/Length 8>>\nstream\n9 0 null\nendstream"
	data := xrefStreamPDF(2, map[int]string{3: objstm}, []int{3}, func(offs map[int]int) []xrefEntry {
		return []xrefEntry{{0, 0, 0}, {2, 3, 0}, {1, offs[2], 0}, {1, offs[3], 0}}
	})
	err := mustFailFast(t, data, 10*time.Second)
	if !errors.Is(err, errExtractTimeout) {
		t.Errorf("err = %v, want timeout", err)
	}
}

// /Kids [self] with a large /Count loops forever in Reader.Page upstream.
func TestExtractPDFCyclicPageTreeTimesOut(t *testing.T) {
	withExtractTimeout(t, 2*time.Second)
	data := classicPDF("<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[2 0 R]/Count 5>>")
	err := mustFailFast(t, data, 10*time.Second)
	if !errors.Is(err, errExtractTimeout) {
		t.Errorf("err = %v, want timeout", err)
	}
}

func TestExtractPDFDeepNestingSurvives(t *testing.T) {
	deep := strings.Repeat("[", 200000) + strings.Repeat("]", 200000)
	data := classicPDF("<</Type/Catalog/Pages 2 0 R/X "+deep+">>", "<</Type/Pages/Kids[]/Count 0>>")
	start := time.Now()
	_, _ = ExtractPDF(context.Background(), data) // any outcome but a crash or hang
	if time.Since(start) > 15*time.Second {
		t.Fatal("deep nesting took too long")
	}
}

// A FlateDecode content stream that inflates to 768 MB of string literal.
func TestExtractPDFFlateBombHitsMemoryLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a 768 MB deflate stream")
	}
	var z bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
	_, _ = io.WriteString(zw, "BT /F1 12 Tf 10 10 Td (")
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	for i := 0; i < 768; i++ {
		_, _ = zw.Write(chunk)
	}
	_, _ = io.WriteString(zw, ") Tj ET")
	_ = zw.Close()
	data := classicPDF(
		"<</Type/Catalog/Pages 2 0 R>>",
		"<</Type/Pages/Kids[3 0 R]/Count 1>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Resources<<>>/Contents 4 0 R>>",
		fmt.Sprintf("<</Length %d/Filter/FlateDecode>>\nstream\n%s\nendstream", z.Len(), z.String()),
	)
	t.Logf("bomb: %d bytes compressed", len(data))
	err := mustFailFast(t, data, 30*time.Second)
	if !errors.Is(err, errExtractLimit) && !errors.Is(err, errExtractTimeout) {
		t.Errorf("err = %v, want memory limit", err)
	}
}

func TestExtractPDFLimits(t *testing.T) {
	if _, err := ExtractPDF(context.Background(), nil); err == nil {
		t.Error("empty input must fail")
	}
	if _, err := ExtractPDF(context.Background(), make([]byte, maxExtractInput+1)); err == nil || !strings.Contains(err.Error(), "MB") {
		t.Errorf("oversized input: %v", err)
	}
	if _, err := ExtractPDF(context.Background(), []byte("not a pdf at all")); err == nil || err.Error() != "not a readable PDF" {
		t.Errorf("garbage: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	withExtractTimeout(t, 10*time.Second)
	data := classicPDF("<</Type/Catalog/Pages 2 0 R>>", "<</Type/Pages/Kids[2 0 R]/Count 5>>")
	if _, err := ExtractPDF(ctx, data); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled ctx: %v", err)
	}
}

func TestWorkerEnvCarriesNoSecrets(t *testing.T) {
	t.Setenv("SYNUS_VAULT_KEY", "s3cret")
	for _, kv := range workerEnv(kindPDF, "/tmp/x") {
		k := kv[:strings.IndexByte(kv, '=')]
		switch k {
		case workerEnvKind, workerEnvTmp, "TMPDIR", "TMP", "TEMP", "SystemRoot":
		default:
			t.Errorf("unexpected worker env %q", kv)
		}
		if strings.Contains(kv, "s3cret") {
			t.Errorf("secret leaked: %q", kv)
		}
	}
}

// ---- crafted XLSX ----

func rezip(t *testing.T, src []byte, replace map[string][]byte, extra map[string][]byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		w, _ := zw.Create(f.Name)
		if b, ok := replace[f.Name]; ok {
			_, _ = w.Write(b)
			continue
		}
		rc, _ := f.Open()
		_, _ = io.Copy(w, rc)
		rc.Close()
	}
	for name, b := range extra {
		w, _ := zw.Create(name)
		_, _ = w.Write(b)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func baseXLSX(t *testing.T) []byte {
	t.Helper()
	f := excelize.NewFile()
	_ = f.SetCellValue("Sheet1", "A1", "hello")
	var b bytes.Buffer
	if err := f.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestExtractXLSXZipBombRefused(t *testing.T) {
	// An extra entry that unpacks to 200 MB of zeros (about 200 KB packed).
	var big bytes.Buffer
	zw := zip.NewWriter(&big)
	w, _ := zw.Create("xl/media/bomb.bin")
	zeros := make([]byte, 1<<20)
	for i := 0; i < 200; i++ {
		_, _ = w.Write(zeros)
	}
	_ = zw.Close()
	zr, _ := zip.NewReader(bytes.NewReader(big.Bytes()), int64(big.Len()))
	rc, _ := zr.File[0].Open()
	payload, _ := io.ReadAll(rc)
	data := rezip(t, baseXLSX(t), nil, map[string][]byte{"xl/media/bomb.bin": payload})

	if _, err := ExtractText(context.Background(), "b.xlsx", "", data); err == nil {
		t.Fatal("zip bomb must be refused")
	}
	// The worker refuses it too (defence in depth).
	if code := runWorker(kindXLSX, t.TempDir(), bytes.NewReader(data), io.Discard); code != exitUnreadable {
		t.Errorf("worker exit = %d", code)
	}
}

// One row of cells that all reference a 2 MB shared string: building the row
// would need ~4 GB. The worker's memory limit stops it.
func TestExtractXLSXSharedStringAmplification(t *testing.T) {
	if testing.Short() {
		t.Skip("memory-limit test")
	}
	sst := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="1" uniqueCount="1"><si><t>` +
		strings.Repeat("A", 2<<20) + `</t></si></sst>`
	var row strings.Builder
	for i := 1; i <= 2000; i++ {
		fmt.Fprintf(&row, `<c r="%s1" t="s"><v>0</v></c>`, colName(i))
	}
	sheet := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1">` +
		row.String() + `</row></sheetData></worksheet>`
	data := rezip(t, baseXLSX(t), map[string][]byte{"xl/sharedStrings.xml": []byte(sst), "xl/worksheets/sheet1.xml": []byte(sheet)}, nil)
	start := time.Now()
	_, err := ExtractText(context.Background(), "amp.xlsx", "", data)
	if err == nil {
		t.Fatal("amplified workbook must not extract")
	}
	if !errors.Is(err, errExtractLimit) && !errors.Is(err, errExtractTimeout) {
		t.Errorf("err = %v", err)
	}
	if time.Since(start) > 30*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
}

func colName(n int) string {
	s := ""
	for n > 0 {
		n--
		s = string(rune('A'+n%26)) + s
		n /= 26
	}
	return s
}

func TestExtractXLSXRowAndBudgetCaps(t *testing.T) {
	f := excelize.NewFile()
	sw, _ := f.NewStreamWriter("Sheet1")
	for i := 1; i <= xlsxMaxRows+50; i++ {
		cell, _ := excelize.CoordinatesToCellName(1, i)
		_ = sw.SetRow(cell, []any{"r", i})
	}
	_ = sw.Flush()
	var b bytes.Buffer
	_ = f.Write(&b)
	txt, err := ExtractText(context.Background(), "many.xlsx", "", b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(txt, "r\t1\n") || !strings.Contains(txt, "... (more rows)") || strings.Contains(txt, fmt.Sprintf("r\t%d\n", xlsxMaxRows+1)) {
		t.Errorf("row cap not applied (len %d)", len(txt))
	}
}

// ---- search ----

type recordRT struct {
	hosts []string
	body  string
}

func (r *recordRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r.hosts = append(r.hosts, req.URL.Host)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(r.body)), Request: req}, nil
}

func TestSearchKeyNeverSentToSearxngURL(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1) }))
	defer srv.Close()
	for _, c := range []struct{ provider, host, body string }{
		{"brave", "api.search.brave.com", `{"web":{"results":[]}}`},
		{"tavily", "api.tavily.com", `{"results":[]}`},
		{"", "html.duckduckgo.com", `<html></html>`},
	} {
		rt := &recordRT{body: c.body}
		s := &Searcher{Provider: c.provider, APIKey: "paid-key", BaseURL: srv.URL, Client: &http.Client{Transport: rt}}
		if _, err := s.Search(context.Background(), "q", 3); err != nil {
			t.Fatalf("%s: %v", c.provider, err)
		}
		if len(rt.hosts) != 1 || rt.hosts[0] != c.host {
			t.Errorf("%s went to %v, want %s", c.provider, rt.hosts, c.host)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("the SearXNG URL received %d requests", hits.Load())
	}
}

func TestSearchRefusesCrossHostRedirect(t *testing.T) {
	var leaked atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(r.Header.Get("X-Subscription-Token"))
		_, _ = io.WriteString(w, `{"web":{"results":[]}}`)
	}))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer first.Close()
	s := &Searcher{Provider: "brave", APIKey: "paid-key", Client: newSearchClient(&Guard{AllowPrivate: true}), endpoint: first.URL}
	if _, err := s.Search(context.Background(), "q", 3); err == nil {
		t.Error("cross-host redirect must fail")
	}
	if v, _ := leaked.Load().(string); v != "" {
		t.Errorf("key forwarded on redirect: %q", v)
	}
	// The trusted (SearXNG) client refuses it too.
	s = &Searcher{Provider: "searxng", BaseURL: first.URL, TrustedClient: newTrustedSearchClient()}
	if _, err := s.Search(context.Background(), "q", 3); err == nil {
		t.Error("searxng cross-host redirect must fail")
	}
}

func TestSearcherFromEnvClients(t *testing.T) {
	s := SearcherFromEnv(func(string) string { return "" })
	for name, c := range map[string]*http.Client{"public": s.Client, "trusted": s.TrustedClient} {
		tr, ok := c.Transport.(*http.Transport)
		if !ok || tr.Proxy != nil {
			t.Errorf("%s client must not use proxies from the environment", name)
		}
		if c.CheckRedirect == nil {
			t.Errorf("%s client has no redirect policy", name)
		}
	}
	// The public client is SSRF-guarded.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	if _, err := (&Searcher{Client: s.Client, endpoint: srv.URL}).Search(context.Background(), "q", 1); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Errorf("guarded client reached loopback: %v", err)
	}
}

// ---- HTML ----

func TestHTMLToTextImpliedEndTags(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
		bad      []string
	}{
		{"unclosed head", `<html><head><title>T</title><meta charset="utf-8"><style>.x{}</style><p>Body text here</p>`,
			[]string{"T", "Body text here"}, []string{".x{}"}},
		{"head then body", `<head><link rel="x"><body><h1>Hi</h1>`, []string{"# Hi"}, nil},
		{"unclosed select", `<p>before</p><select><option>opt1<option>opt2<p>after the form</p>`,
			[]string{"before", "after the form"}, []string{"opt1", "opt2"}},
		{"object fallback", `<p>a</p><object data="x.swf"><param name="q" value="1">Fallback text`,
			[]string{"Fallback text"}, nil},
		{"unclosed svg ends at body end", `<p>x</p><svg><text>drawing</text></body><p>tail</p>`,
			[]string{"x"}, []string{"drawing"}},
		{"closed head still skipped", `<head><meta name="d" content="c"><script>s()</script></head><body>ok</body>`,
			[]string{"ok"}, []string{"s()"}},
	}
	for _, c := range cases {
		got := HTMLToText(strings.NewReader(c.in))
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q in %q", c.name, w, got)
			}
		}
		for _, b := range c.bad {
			if strings.Contains(got, b) {
				t.Errorf("%s: contains %q in %q", c.name, b, got)
			}
		}
	}
}
