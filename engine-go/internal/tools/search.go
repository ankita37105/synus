package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// MaxSearchResults is the cap of web_search max_results.
const MaxSearchResults = 8

// SearchResult is one hit.
type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// Searcher implements web_search. Provider is "", "duckduckgo", "brave",
// "tavily" or "searxng".
type Searcher struct {
	Provider string
	APIKey   string // brave, tavily
	BaseURL  string // the SearXNG instance; used only when Provider is "searxng"
	// Client is used for the public providers (DuckDuckGo, Brave, Tavily). The
	// default is SSRF-guarded, ignores proxy variables and refuses cross-host
	// redirects, so an API key never leaves the provider's host.
	Client *http.Client
	// TrustedClient is used for the operator-configured SearXNG URL, which may
	// be private: no SSRF guard, but no proxies and same-host redirects only.
	// When nil, Client is used.
	TrustedClient *http.Client

	endpoint string // tests only: overrides the public providers' endpoint
}

// SearcherFromEnv builds the searcher from SYNUS_SEARCH_PROVIDER,
// SYNUS_SEARCH_API_KEY and SYNUS_SEARXNG_URL (get is envcfg.Get).
// SYNUS_ALLOW_PRIVATE_HOSTS=1 lifts the SSRF deny-list as for fetch_url.
func SearcherFromEnv(get func(string) string) *Searcher {
	g := &Guard{AllowPrivate: get("SYNUS_ALLOW_PRIVATE_HOSTS") == "1"}
	return &Searcher{
		Provider:      strings.ToLower(strings.TrimSpace(get("SYNUS_SEARCH_PROVIDER"))),
		APIKey:        strings.TrimSpace(get("SYNUS_SEARCH_API_KEY")),
		BaseURL:       strings.TrimSpace(get("SYNUS_SEARXNG_URL")),
		Client:        newSearchClient(g),
		TrustedClient: newTrustedSearchClient(),
	}
}

const searchTimeout = 20 * time.Second

// sameHostRedirects allows at most 3 redirects, all to the original scheme
// and host (Go would forward custom headers such as X-Subscription-Token to
// any host), then applies next (the SSRF guard) when set.
func sameHostRedirects(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if o := via[0].URL; req.URL.Host != o.Host || req.URL.Scheme != o.Scheme {
			return errors.New("redirect to another host refused")
		}
		if next != nil {
			return next(req, via)
		}
		return nil
	}
}

func newSearchClient(g *Guard) *http.Client {
	c := g.NewClient(searchTimeout) // no proxies, every dial and redirect guarded
	c.CheckRedirect = sameHostRedirects(c.CheckRedirect)
	return c
}

func newTrustedSearchClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return &http.Client{Timeout: searchTimeout, Transport: tr, CheckRedirect: sameHostRedirects(nil)}
}

func (s *Searcher) client(trusted bool) *http.Client {
	if trusted && s.TrustedClient != nil {
		return s.TrustedClient
	}
	if s.Client != nil {
		return s.Client
	}
	if trusted {
		return newTrustedSearchClient()
	}
	return newSearchClient(&Guard{})
}

// publicEndpoint is def unless a test overrides it. BaseURL is never used
// here: it belongs to SearXNG, and the Brave/Tavily key must not go there.
func (s *Searcher) publicEndpoint(def string) string {
	if s.endpoint != "" {
		return s.endpoint
	}
	return def
}

// Search runs the query.
func (s *Searcher) Search(ctx context.Context, query string, max int) ([]SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("query is required")
	}
	if len(query) > 400 {
		query = query[:400]
	}
	if max <= 0 {
		max = 5
	}
	if max > MaxSearchResults {
		max = MaxSearchResults
	}
	var res []SearchResult
	var err error
	switch s.Provider {
	case "", "duckduckgo", "ddg":
		res, err = s.ddg(ctx, query)
	case "brave":
		res, err = s.brave(ctx, query, max)
	case "tavily":
		res, err = s.tavily(ctx, query, max)
	case "searxng":
		res, err = s.searxng(ctx, query)
	default:
		return nil, fmt.Errorf("unknown search provider %q", s.Provider)
	}
	if err != nil {
		return nil, err
	}
	if len(res) > max {
		res = res[:max]
	}
	return res, nil
}

func (s *Searcher) do(req *http.Request, trusted bool) ([]byte, error) {
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; SynusAgent/1.0)")
	resp, err := s.client(trusted).Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("search request failed: %s", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("search request failed: %s", err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("the search provider answered HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// ---- DuckDuckGo HTML ----

func (s *Searcher) ddg(ctx context.Context, q string) ([]SearchResult, error) {
	base := s.publicEndpoint("https://html.duckduckgo.com/html/")
	form := url.Values{"q": {q}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, err := s.do(req, false)
	if err != nil {
		return nil, err
	}
	return ParseDDG(body), nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func textOf(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(sb.String()), " ")
}

// ParseDDG extracts results from DuckDuckGo's HTML endpoint.
func ParseDDG(page []byte) []SearchResult {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil
	}
	var out []SearchResult
	var cur *SearchResult
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			switch {
			case hasClass(n, "result__a"):
				if u := ddgTarget(attr(n, "href")); u != "" {
					out = append(out, SearchResult{Title: textOf(n), URL: u})
					cur = &out[len(out)-1]
				} else {
					cur = nil
				}
			case hasClass(n, "result__snippet"):
				if cur != nil {
					cur.Snippet = textOf(n)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	// Drop ads and anything that is not an http(s) link.
	res := out[:0]
	for _, r := range out {
		if strings.Contains(r.URL, "duckduckgo.com/y.js") {
			continue
		}
		res = append(res, r)
	}
	return res
}

// ddgTarget unwraps DuckDuckGo's //duckduckgo.com/l/?uddg=<url> redirect links.
func ddgTarget(href string) string {
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if t := u.Query().Get("uddg"); t != "" {
		href = t
		if u, err = url.Parse(href); err != nil {
			return ""
		}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return href
}

// ---- Brave ----

func (s *Searcher) brave(ctx context.Context, q string, n int) ([]SearchResult, error) {
	if s.APIKey == "" {
		return nil, errors.New("SYNUS_SEARCH_API_KEY is not set for the brave search provider")
	}
	base := s.publicEndpoint("https://api.search.brave.com/res/v1/web/search")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?q="+url.QueryEscape(q)+"&count="+strconv.Itoa(n), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", s.APIKey)
	body, err := s.do(req, false)
	if err != nil {
		return nil, err
	}
	var out struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errors.New("unreadable answer from the search provider")
	}
	var res []SearchResult
	for _, r := range out.Web.Results {
		res = append(res, SearchResult{Title: stripTags(r.Title), URL: r.URL, Snippet: stripTags(r.Description)})
	}
	return res, nil
}

func stripTags(s string) string {
	return strings.Join(strings.Fields(HTMLToText(strings.NewReader(s))), " ")
}

// ---- Tavily ----

func (s *Searcher) tavily(ctx context.Context, q string, n int) ([]SearchResult, error) {
	if s.APIKey == "" {
		return nil, errors.New("SYNUS_SEARCH_API_KEY is not set for the tavily search provider")
	}
	base := s.publicEndpoint("https://api.tavily.com/search")
	payload, _ := json.Marshal(map[string]any{"query": q, "max_results": n})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.APIKey)
	body, err := s.do(req, false)
	if err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errors.New("unreadable answer from the search provider")
	}
	var res []SearchResult
	for _, r := range out.Results {
		res = append(res, SearchResult{Title: r.Title, URL: r.URL, Snippet: clipRunes(r.Content, 400)})
	}
	return res, nil
}

// ---- SearXNG ----

func (s *Searcher) searxng(ctx context.Context, q string) ([]SearchResult, error) {
	if s.BaseURL == "" {
		return nil, errors.New("SYNUS_SEARXNG_URL is not set for the searxng search provider")
	}
	base := strings.TrimRight(s.BaseURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/search?format=json&q="+url.QueryEscape(q), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	body, err := s.do(req, true)
	if err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errors.New("unreadable answer from the search provider")
	}
	var res []SearchResult
	for _, r := range out.Results {
		res = append(res, SearchResult{Title: r.Title, URL: r.URL, Snippet: clipRunes(r.Content, 400)})
	}
	return res, nil
}

func clipRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
