package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// MaxFetchBytes caps a fetched body.
const MaxFetchBytes = 2 << 20

// Fetcher implements fetch_url.
type Fetcher struct {
	Guard  *Guard
	Client *http.Client // defaults to Guard.NewClient
}

// NewFetcher returns a fetcher with an SSRF-guarded client.
func NewFetcher(g *Guard) *Fetcher {
	return &Fetcher{Guard: g, Client: g.NewClient(30 * time.Second)}
}

// FetchResult is a fetched page.
type FetchResult struct {
	URL         string
	ContentType string
	Text        string
	Truncated   bool
}

// Fetch GETs rawURL and returns its text (HTML converted, text types as is).
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (FetchResult, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return FetchResult{}, errors.New("invalid url")
	}
	if u.Scheme == "" {
		u, err = url.Parse("https://" + strings.TrimSpace(rawURL))
		if err != nil {
			return FetchResult{}, errors.New("invalid url")
		}
	}
	if err := f.Guard.Check(ctx, u); err != nil {
		return FetchResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return FetchResult{}, errors.New("invalid url")
	}
	req.Header.Set("User-Agent", "SynusAgent/1.0 (+https://synus.app)")
	req.Header.Set("Accept", "text/html,text/plain,application/json,application/xml;q=0.9,*/*;q=0.5")
	resp, err := f.Client.Do(req)
	if err != nil {
		// Do not echo transport details beyond the guard's message.
		var ue *url.Error
		if errors.As(err, &ue) && errors.Is(ue.Err, ErrBlocked) {
			return FetchResult{}, ue.Err
		}
		if errors.Is(err, ErrBlocked) {
			return FetchResult{}, err
		}
		return FetchResult{}, fmt.Errorf("request failed: %s", shortErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return FetchResult{}, fmt.Errorf("the server answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxFetchBytes+1))
	if err != nil {
		return FetchResult{}, fmt.Errorf("reading the response failed: %s", shortErr(err))
	}
	res := FetchResult{URL: resp.Request.URL.String()}
	if len(body) > MaxFetchBytes {
		body = body[:MaxFetchBytes]
		res.Truncated = true
	}
	ct := resp.Header.Get("Content-Type")
	mt, _, _ := mime.ParseMediaType(ct)
	res.ContentType = mt
	switch {
	case mt == "text/html" || mt == "application/xhtml+xml" || (mt == "" && looksHTML(body)):
		r, err := charset.NewReader(bytes.NewReader(body), ct)
		if err != nil {
			r = bytes.NewReader(body)
		}
		res.Text = HTMLToText(r)
	case mt == "application/pdf":
		txt, err := ExtractPDF(ctx, body)
		if err != nil {
			return FetchResult{}, err
		}
		res.Text = txt
	case strings.HasPrefix(mt, "text/"), mt == "application/json", mt == "application/xml", mt == "application/rss+xml",
		mt == "application/atom+xml", strings.HasSuffix(mt, "+json"), strings.HasSuffix(mt, "+xml"), mt == "":
		res.Text = strings.ToValidUTF8(string(body), "�")
	default:
		return FetchResult{}, fmt.Errorf("unsupported content type %q", mt)
	}
	return res, nil
}

func shortErr(err error) string {
	s := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) {
		s = ue.Err.Error()
	}
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func looksHTML(b []byte) bool {
	n := len(b)
	if n > 512 {
		n = 512
	}
	h := strings.ToLower(string(b[:n]))
	return strings.Contains(h, "<html") || strings.Contains(h, "<!doctype html") || strings.Contains(h, "<body")
}

var blockTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "header": true, "footer": true, "main": true,
	"ul": true, "ol": true, "li": true, "table": true, "tr": true, "br": true, "hr": true, "blockquote": true,
	"pre": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "dl": true, "dt": true,
	"dd": true, "figure": true, "figcaption": true, "form": true, "nav": true, "aside": true,
}

// skipTags are dropped with their content. <object> is not among them: its
// content is the fallback text a browser shows.
var skipTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "svg": true, "template": true, "iframe": true,
	"head": true, "canvas": true, "select": true,
}

// headTags may appear in <head>; any other tag ends it (HTML5 lets </head>
// be omitted). Only <option>, <optgroup> and <hr> keep a <select> open.
var (
	headTags   = map[string]bool{"head": true, "title": true, "meta": true, "link": true, "style": true, "script": true, "noscript": true, "base": true, "template": true}
	selectTags = map[string]bool{"select": true, "option": true, "optgroup": true, "hr": true}
)

// skipState tracks the open skipped elements. The tokenizer does not insert
// implied end tags, so a never-closed <head> or <select> is closed here the
// way a browser would, instead of hiding the rest of the page.
type skipState struct{ open []string }

func (k *skipState) active() bool { return len(k.open) > 0 }

func (k *skipState) top() string {
	if len(k.open) == 0 {
		return ""
	}
	return k.open[len(k.open)-1]
}

// implied closes <head> or <select> when tag cannot be inside them.
func (k *skipState) implied(tag string) {
	for {
		switch t := k.top(); {
		case t == "head" && !headTags[tag], t == "select" && !selectTags[tag]:
			k.open = k.open[:len(k.open)-1]
			continue
		}
		return
	}
}

// end handles an end tag: it closes the innermost open element of that name
// and everything opened inside it; </body> and </html> close everything.
func (k *skipState) end(tag string) {
	if tag == "body" || tag == "html" {
		k.open = k.open[:0]
		return
	}
	for i := len(k.open) - 1; i >= 0; i-- {
		if k.open[i] == tag {
			k.open = k.open[:i]
			return
		}
	}
	k.implied(tag)
}

// HTMLToText converts HTML to readable plain text: scripts and styles dropped,
// block elements separated by newlines, headings and list items marked.
func HTMLToText(r io.Reader) string {
	z := html.NewTokenizer(r)
	var sb strings.Builder
	var skip skipState
	title := ""
	inTitle := false
	nl := func() {
		s := sb.String()
		if s != "" && !strings.HasSuffix(s, "\n") {
			sb.WriteByte('\n')
		}
	}
	for {
		tok := z.Next()
		switch tok {
		case html.ErrorToken:
			out := collapse(sb.String())
			if title != "" && !strings.Contains(out, title) {
				out = title + "\n\n" + out
			}
			return out
		case html.TextToken:
			if inTitle {
				title += strings.TrimSpace(string(z.Text()))
				continue
			}
			if skip.active() {
				continue
			}
			t := string(z.Text())
			if r, _ := utf8.DecodeRuneInString(t); unicode.IsSpace(r) {
				if s := sb.String(); s != "" && !strings.HasSuffix(s, " ") && !strings.HasSuffix(s, "\n") {
					sb.WriteByte(' ')
				}
			}
			if strings.TrimSpace(t) == "" {
				if s := sb.String(); s != "" && !strings.HasSuffix(s, " ") && !strings.HasSuffix(s, "\n") {
					sb.WriteByte(' ')
				}
				continue
			}
			sb.WriteString(strings.Join(strings.Fields(t), " "))
			if strings.HasSuffix(t, " ") || strings.HasSuffix(t, "\n") {
				sb.WriteByte(' ')
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "title" {
				inTitle = true
				continue
			}
			skip.implied(tag)
			if skipTags[tag] {
				if tok == html.StartTagToken {
					skip.open = append(skip.open, tag)
				}
				continue
			}
			if skip.active() {
				continue
			}
			if blockTags[tag] {
				nl()
			}
			switch tag {
			case "li":
				sb.WriteString("- ")
			case "h1", "h2", "h3", "h4", "h5", "h6":
				sb.WriteString(strings.Repeat("#", int(tag[1]-'0')) + " ")
			case "td", "th":
				sb.WriteString(" | ")
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "title" {
				inTitle = false
				continue
			}
			if skip.active() {
				skip.end(tag)
				continue
			}
			if blockTags[tag] {
				nl()
				if tag == "p" || strings.HasPrefix(tag, "h") && len(tag) == 2 {
					sb.WriteByte('\n')
				}
			}
		}
	}
}

// collapse trims trailing spaces per line and limits blank runs to one line.
func collapse(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			blank++
			if blank > 1 || len(out) == 0 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
