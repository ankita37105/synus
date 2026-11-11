package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/synus/hub/internal/files"
)

func TestIsBlockedIP(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true}, {"10.1.2.3", true}, {"172.16.0.1", true}, {"172.31.255.255", true}, {"192.168.1.1", true},
		{"169.254.169.254", true}, {"100.64.0.1", true}, {"0.0.0.0", true}, {"224.0.0.1", true}, {"255.255.255.255", true},
		{"::1", true}, {"::", true}, {"fe80::1", true}, {"fc00::1", true}, {"fd12:3456::1", true}, {"::ffff:127.0.0.1", true},
		{"::ffff:10.0.0.1", true}, {"64:ff9b::7f00:1", true}, {"2002:7f00:1::1", true}, {"fd00:ec2::254", true},
		{"8.8.8.8", false}, {"1.1.1.1", false}, {"93.184.216.34", false}, {"172.32.0.1", false}, {"2606:4700:4700::1111", false},
		{"::ffff:8.8.8.8", false}, {"::7f00:1", true}, {"::a9fe:a9fe", true}, {"::a00:1", true},
		{"2001:0:4136:e378:8000:63bf:3fff:fdd2", true}, {"2001:10::1", true}, {"2001:20::1", true},
		{"2001:4860:4860::8888", false},
	}
	for _, c := range cases {
		if got := IsBlockedIP(netip.MustParseAddr(c.ip)); got != c.blocked {
			t.Errorf("IsBlockedIP(%s) = %v, want %v", c.ip, got, c.blocked)
		}
	}
}

func TestGuardCheck(t *testing.T) {
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "public.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "rebind.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.0.0.5")}, nil
		case "meta.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "v6.example":
			return []netip.Addr{netip.MustParseAddr("::1")}, nil
		}
		return nil, errors.New("nxdomain")
	}
	g := &Guard{Resolve: resolve}
	cases := []struct {
		url string
		ok  bool
	}{
		{"https://public.example/page", true},
		{"http://public.example:8080/x", true},
		{"https://rebind.example/", false},
		{"http://meta.example/latest/meta-data", false},
		{"http://v6.example/", false},
		{"http://127.0.0.1/", false},
		{"http://127.0.0.1:8080/", false},
		{"http://[::1]/", false},
		{"http://[::ffff:7f00:1]/", false},
		{"http://169.254.169.254/latest/meta-data/", false},
		{"http://10.0.0.1/", false},
		{"http://192.168.0.10/admin", false},
		{"http://2130706433/", false},
		{"http://0x7f.0.0.1/", false},
		{"http://0177.0.0.1/", false},
		{"http://localhost/", false},
		{"http://foo.localhost/", false},
		{"http://printer.local/", false},
		{"http://metadata.google.internal/", false},
		{"https://user:pw@public.example/", false},
		{"ftp://public.example/file", false},
		{"file:///etc/passwd", false},
		{"gopher://public.example/", false},
		{"https://public.example:22/", false},
		{"https://public.example:6379/", false},
		{"https://nxdomain.example/", false},
		{"https:///nohost", false},
	}
	for _, c := range cases {
		u, err := url.Parse(c.url)
		if err != nil {
			t.Fatalf("parse %q: %v", c.url, err)
		}
		err = g.Check(context.Background(), u)
		if (err == nil) != c.ok {
			t.Errorf("Check(%q) err=%v, want ok=%v", c.url, err, c.ok)
		}
	}
	// Private hosts pass only when explicitly allowed.
	u, _ := url.Parse("http://127.0.0.1:9999/")
	if err := (&Guard{AllowPrivate: true}).Check(context.Background(), u); err != nil {
		t.Errorf("AllowPrivate: %v", err)
	}
}

func TestDialControlBlocksPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "secret") }))
	defer srv.Close()
	g := &Guard{}
	c := g.NewClient(5 * time.Second)
	resp, err := c.Get(srv.URL) // 127.0.0.1: refused at connect time
	if err == nil {
		resp.Body.Close()
		t.Fatal("dial to loopback must be refused")
	}
	if !strings.Contains(err.Error(), "blocked address") {
		t.Errorf("error = %v", err)
	}
	c2 := (&Guard{AllowPrivate: true}).NewClient(5 * time.Second)
	resp, err = c2.Get(srv.URL)
	if err != nil {
		t.Fatalf("AllowPrivate dial: %v", err)
	}
	resp.Body.Close()
}

func TestRedirectIsRechecked(t *testing.T) {
	g := &Guard{Resolve: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}}
	// The first hop is allowed (public.example), the redirect points at the
	// metadata address and must be refused before it is requested.
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	client := g.NewClient(5 * time.Second)
	client.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr) // every host -> the test server
	}}
	f := &Fetcher{Guard: g, Client: client}
	_, err := f.Fetch(context.Background(), "http://public.example/start")
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("err = %v, want ErrBlocked", err)
	}
	if hits != 1 {
		t.Errorf("server hit %d times", hits)
	}
}

func TestFetchHTMLAndCaps(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><head><title>Hello Title</title><style>.x{color:red}</style></head><body>
<script>var secret=1;</script><h1>Heading</h1><p>First <b>bold</b> paragraph.</p><ul><li>one</li><li>two</li></ul>
<table><tr><td>a</td><td>b</td></tr></table><noscript>no js</noscript></body></html>`)
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(bytes.Repeat([]byte("a"), MaxFetchBytes+5000))
	})
	mux.HandleFunc("/bin", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte{1, 2, 3})
	})
	mux.HandleFunc("/404", http.NotFound)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	f := NewFetcher(&Guard{AllowPrivate: true})

	res, err := f.Fetch(context.Background(), srv.URL+"/page")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Hello Title", "# Heading", "First bold paragraph.", "- one", "- two"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("text missing %q:\n%s", want, res.Text)
		}
	}
	for _, bad := range []string{"secret", "color:red", "no js"} {
		if strings.Contains(res.Text, bad) {
			t.Errorf("text contains %q:\n%s", bad, res.Text)
		}
	}
	res, err = f.Fetch(context.Background(), srv.URL+"/big")
	if err != nil || !res.Truncated || len(res.Text) != MaxFetchBytes {
		t.Errorf("big: err=%v truncated=%v len=%d", err, res.Truncated, len(res.Text))
	}
	if _, err := f.Fetch(context.Background(), srv.URL+"/bin"); err == nil {
		t.Error("binary content must be refused")
	}
	if _, err := f.Fetch(context.Background(), srv.URL+"/404"); err == nil {
		t.Error("HTTP 404 must be an error")
	}
	// A strict fetcher refuses the loopback test server outright.
	if _, err := NewFetcher(&Guard{}).Fetch(context.Background(), srv.URL+"/page"); !errors.Is(err, ErrBlocked) {
		t.Errorf("strict fetch err = %v", err)
	}
}

const ddgSample = `<html><body>
<div class="result"><h2 class="result__title"><a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc%2F&amp;rut=abc">The Go <b>Programming</b> Language</a></h2>
<a class="result__snippet" href="x">Go is an open source programming language.</a></div>
<div class="result"><a class="result__a" href="https://duckduckgo.com/y.js?ad=1">Ad</a><a class="result__snippet">ad text</a></div>
<div class="result"><a class="result__a" href="https://example.org/a">Example</a><a class="result__snippet">Second hit</a></div>
</body></html>`

func TestParseDDG(t *testing.T) {
	r := ParseDDG([]byte(ddgSample))
	if len(r) != 2 {
		t.Fatalf("results = %+v", r)
	}
	if r[0].URL != "https://go.dev/doc/" || r[0].Title != "The Go Programming Language" || !strings.Contains(r[0].Snippet, "open source") {
		t.Errorf("r0 = %+v", r[0])
	}
	if r[1].URL != "https://example.org/a" {
		t.Errorf("r1 = %+v", r[1])
	}
}

func TestSearchProviders(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ddg", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("q") != "golang" {
			http.Error(w, "bad", 400)
			return
		}
		_, _ = io.WriteString(w, ddgSample)
	})
	mux.HandleFunc("/brave", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Subscription-Token") != "k" || r.URL.Query().Get("count") != "3" {
			http.Error(w, "bad", 401)
			return
		}
		_, _ = io.WriteString(w, `{"web":{"results":[{"title":"<strong>B</strong>1","url":"https://b.example","description":"d <b>1</b>"}]}}`)
	})
	mux.HandleFunc("/tavily", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.Header.Get("Authorization") != "Bearer k" || in["query"] != "golang" {
			http.Error(w, "bad", 401)
			return
		}
		_, _ = io.WriteString(w, `{"results":[{"title":"T","url":"https://t.example","content":"c"}]}`)
	})
	mux.HandleFunc("/searx/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" {
			http.Error(w, "bad", 400)
			return
		}
		_, _ = io.WriteString(w, `{"results":[{"title":"S","url":"https://s.example","content":"sc"},{"title":"S2","url":"https://s2.example","content":""}]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := srv.Client()
	ctx := context.Background()

	res, err := (&Searcher{Client: c, endpoint: srv.URL + "/ddg"}).Search(ctx, "golang", 5)
	if err != nil || len(res) != 2 {
		t.Fatalf("ddg: %v %v", res, err)
	}
	res, err = (&Searcher{Provider: "brave", APIKey: "k", Client: c, endpoint: srv.URL + "/brave"}).Search(ctx, "golang", 3)
	if err != nil || len(res) != 1 || res[0].Title != "B1" || res[0].Snippet != "d 1" {
		t.Fatalf("brave: %+v %v", res, err)
	}
	res, err = (&Searcher{Provider: "tavily", APIKey: "k", Client: c, endpoint: srv.URL + "/tavily"}).Search(ctx, "golang", 5)
	if err != nil || len(res) != 1 || res[0].URL != "https://t.example" {
		t.Fatalf("tavily: %+v %v", res, err)
	}
	res, err = (&Searcher{Provider: "searxng", Client: c, BaseURL: srv.URL + "/searx"}).Search(ctx, "golang", 1)
	if err != nil || len(res) != 1 {
		t.Fatalf("searxng (max 1): %+v %v", res, err)
	}
	if _, err := (&Searcher{Provider: "brave", Client: c}).Search(ctx, "x", 5); err == nil {
		t.Error("brave without key must fail")
	}
	if _, err := (&Searcher{Provider: "nope", Client: c}).Search(ctx, "x", 5); err == nil {
		t.Error("unknown provider must fail")
	}
	if _, err := (&Searcher{Client: c}).Search(ctx, "  ", 5); err == nil {
		t.Error("empty query must fail")
	}
}

const sampleMD = "# Quarterly Report\n\nThis is **bold**, *italic* and `code` text with ünïcödé and Привет.\n\n" +
	"## Items\n\n- first\n- second\n  - nested\n\n1. one\n2. two\n\nbetween lists\n\n1. restart\n\n" +
	"| Name | Qty |\n|------|-----|\n| Apples | 3 |\n| Pears | 12 |\n\n> quoted\n\n---\n\n```\ncode block\n```\n"

func TestDOCX(t *testing.T) {
	data, err := BuildDOCX(sampleMD, "Report")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		parts[f.Name] = string(b)
		// Every part must be well-formed XML.
		dec := xml.NewDecoder(bytes.NewReader(b))
		for {
			if _, err := dec.Token(); err != nil {
				if err != io.EOF {
					t.Errorf("%s: malformed XML: %v", f.Name, err)
				}
				break
			}
		}
	}
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml", "word/numbering.xml"} {
		if parts[name] == "" {
			t.Errorf("missing part %s", name)
		}
	}
	doc := parts["word/document.xml"]
	for _, want := range []string{
		`w:pStyle w:val="Heading1"`, "Quarterly Report", `w:pStyle w:val="Heading2"`, "<w:b/>", "<w:i/>",
		"ünïcödé", "Привет", "<w:tbl>", "Apples", `<w:numId w:val="1"/>`, `<w:numId w:val="2"/>`, `<w:numId w:val="3"/>`, "code block",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("document.xml missing %q", want)
		}
	}
	txt, err := ExtractDOCX(data)
	if err != nil || !strings.Contains(txt, "Quarterly Report") || !strings.Contains(txt, "Pears") || !strings.Contains(txt, "Привет") {
		t.Errorf("round trip: %v\n%s", err, txt)
	}
	// XML-hostile text is escaped / stripped.
	data, err = BuildDOCX("a <b> & \x00 c", "t")
	if err != nil {
		t.Fatal(err)
	}
	if txt, _ := ExtractDOCX(data); !strings.Contains(txt, "a <b> & ") {
		t.Errorf("escaped text = %q", txt)
	}
}

func TestPDF(t *testing.T) {
	data, err := BuildPDF(sampleMD+"\nEmoji 😀 and 日本語 are replaced.\n", "Report")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF")) || !bytes.Contains(data[len(data)-64:], []byte("%%EOF")) {
		t.Fatalf("not a PDF: %q ... %q", data[:8], data[len(data)-16:])
	}
	txt, err := ExtractPDF(context.Background(), data)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	for _, want := range []string{"Quarterly", "Apples"} {
		if !strings.Contains(txt, want) {
			t.Errorf("pdf text missing %q:\n%s", want, txt)
		}
	}
	// Long content paginates without error.
	var long strings.Builder
	for i := 0; i < 400; i++ {
		long.WriteString("Paragraph number with some words to fill the page and wrap onto more lines than one. ")
		long.WriteString("\n\n")
	}
	data, err = BuildPDF(long.String(), "long")
	if err != nil || !bytes.HasPrefix(data, []byte("%PDF")) {
		t.Fatalf("long pdf: %v", err)
	}
}

func TestXLSXAndCSV(t *testing.T) {
	for name, content := range map[string]string{
		"array of arrays":  `[["Name","Qty","Code"],["Apples",3,"007"],["Pears","12.5","=1+1"]]`,
		"array of objects": `[{"Name":"Apples","Qty":3,"Code":"007"},{"Name":"Pears","Qty":12.5,"Code":"=1+1"}]`,
		"csv text":         "Name,Qty,Code\nApples,3,007\nPears,12.5,=1+1\n",
		"markdown table":   "| Name | Qty | Code |\n|---|---|---|\n| Apples | 3 | 007 |\n| Pears | 12.5 | =1+1 |\n",
	} {
		t.Run(name, func(t *testing.T) {
			r, err := RenderFile("xlsx", "stock", content)
			if err != nil {
				t.Fatal(err)
			}
			if r.Name != "stock.xlsx" {
				t.Errorf("name = %q", r.Name)
			}
			f, err := excelize.OpenReader(bytes.NewReader(r.Data))
			if err != nil {
				t.Fatalf("excelize cannot read it: %v", err)
			}
			defer f.Close()
			rows, err := f.GetRows("Sheet1")
			if err != nil || len(rows) != 3 || rows[0][0] != "Name" || rows[1][0] != "Apples" || rows[1][1] != "3" || rows[1][2] != "007" || rows[2][1] != "12.5" {
				t.Fatalf("rows = %v err=%v", rows, err)
			}
			if f, _ := f.GetCellFormula("Sheet1", "C3"); f != "" {
				t.Errorf("formula injected: %q", f)
			}
			txt, err := ExtractText(context.Background(), r.Name, r.Mime, r.Data)
			if err != nil || !strings.Contains(txt, "Apples\t3") {
				t.Errorf("extract: %v %q", err, txt)
			}
		})
	}
	c, err := RenderFile("csv", "data.csv", `[["a","b"],["=cmd()","-5"],["x,y","say \"hi\""]]`)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimPrefix(string(c.Data), "\ufeff")
	if !strings.Contains(s, "'=cmd(),-5") || !strings.Contains(s, `"x,y","say ""hi"""`) {
		t.Errorf("csv = %q", s)
	}
	if _, err := RenderFile("xlsx", "x", `not rows [`); err != nil {
		// CSV fallback accepts almost anything; a clear error is only expected for JSON.
		t.Logf("fallback error: %v", err)
	}
	if _, err := RenderFile("xlsx", "x", `[1, {"a":`); err == nil {
		t.Error("broken JSON rows must fail")
	}
}

func TestRenderOtherKinds(t *testing.T) {
	h, err := RenderFile("html", "page", "# T\n\n- a\n- b\n\n<script>alert(1)</script>")
	if err != nil || h.Name != "page.html" {
		t.Fatalf("html: %v %+v", err, h.Name)
	}
	s := string(h.Data)
	if !strings.Contains(s, "<h1>T</h1>") || !strings.Contains(s, "<ul>") || strings.Contains(s, "<script>alert") {
		t.Errorf("html = %s", s)
	}
	m, err := RenderFile("md", "../../etc/notes.docx", "hello")
	if err != nil || m.Name != "notes.md" || string(m.Data) != "hello" {
		t.Errorf("md: %v %+v", err, m.Name)
	}
	if _, err := RenderFile("exe", "a", "x"); err == nil {
		t.Error("unknown kind must fail")
	}
	if _, err := RenderFile("txt", "a", "  "); err == nil {
		t.Error("empty content must fail")
	}
	for in, want := range map[string]string{"": "document.txt", "a/b\\c.txt": "c.txt", "weird:name?.txt": "weird_name_.txt", "Report": "Report.txt"} {
		if got := cleanFilename(in, ".txt"); got != want {
			t.Errorf("cleanFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetCallCreateAndRead(t *testing.T) {
	fs := files.NewFS(t.TempDir())
	set := &Set{Files: fs, Search: &Searcher{}, Fetch: NewFetcher(&Guard{})}
	env := Env{UserID: "u1", TaskID: "t1", ThreadID: "th1"}
	args, _ := json.Marshal(map[string]any{"kind": "docx", "filename": "plan", "content": "# Plan\n\nDo it."})
	res, err := set.Call(context.Background(), env, "create_file", args)
	if err != nil || res.File == nil {
		t.Fatalf("create: %v %+v", err, res)
	}
	if res.File.Name != "plan.docx" || res.File.TaskID != "t1" || res.File.ThreadID != "th1" {
		t.Errorf("file = %+v", res.File)
	}
	rargs, _ := json.Marshal(map[string]string{"file_id": res.File.ID})
	rd, err := set.Call(context.Background(), env, "read_file", rargs)
	if err != nil || !strings.Contains(rd.Text, "Do it.") {
		t.Fatalf("read: %v %q", err, rd.Text)
	}
	// Another user cannot read it.
	if _, err := set.Call(context.Background(), Env{UserID: "u2"}, "read_file", rargs); err == nil {
		t.Error("cross-tenant read must fail")
	}
	// Rows as a JSON array (not a string) work for xlsx.
	rows := json.RawMessage(`[["a","b"],[1,2]]`)
	args, _ = json.Marshal(map[string]any{"kind": "xlsx", "filename": "t.xlsx", "content": rows})
	if res, err := set.Call(context.Background(), env, "create_file", args); err != nil || res.File == nil {
		t.Fatalf("xlsx rows array: %v", err)
	}
	if _, err := set.Call(context.Background(), env, "fetch_url", json.RawMessage(`{"url":"http://169.254.169.254/"}`)); !errors.Is(err, ErrBlocked) {
		t.Errorf("fetch metadata err = %v", err)
	}
	if _, err := set.Call(context.Background(), env, "nope", nil); err == nil {
		t.Error("unknown tool must fail")
	}
	if len(set.Specs()) != 4 {
		t.Errorf("specs = %d", len(set.Specs()))
	}
	for _, sp := range set.Specs() {
		var v map[string]any
		if json.Unmarshal(sp.Parameters, &v) != nil {
			t.Errorf("%s: parameters are not valid JSON", sp.Name)
		}
	}
}
