package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/synus/hub/internal/files"
)

// Result limits (what goes back to the model).
const (
	maxFetchChars = 24000
	maxReadChars  = 40000
)

// Env identifies who a tool call acts for.
type Env struct {
	UserID, TaskID, ThreadID string
}

// Result is a tool's output. File is set when the call created a file.
type Result struct {
	Text string
	File *files.File
}

// Spec describes a tool to the model.
type Spec struct {
	Name, Description string
	Parameters        json.RawMessage
}

// Set is the hub agent's toolbox.
type Set struct {
	Search *Searcher
	Fetch  *Fetcher
	Files  files.Store
}

// NewSet builds the toolbox. get reads configuration (envcfg.Get): the search
// provider variables and SYNUS_ALLOW_PRIVATE_HOSTS=1 (lifts the fetch_url SSRF
// deny-list; development only).
func NewSet(fs files.Store, get func(string) string) *Set {
	g := &Guard{AllowPrivate: get("SYNUS_ALLOW_PRIVATE_HOSTS") == "1"}
	return &Set{Search: SearcherFromEnv(get), Fetch: NewFetcher(g), Files: fs}
}

// Specs lists the tools.
func (s *Set) Specs() []Spec {
	return []Spec{
		{
			Name:        "web_search",
			Description: "Search the web. Returns titles, URLs and snippets. Use fetch_url to read a result in full.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Search query"},` +
				`"max_results":{"type":"integer","minimum":1,"maximum":8,"description":"Number of results (default 5)"}},"required":["query"]}`),
		},
		{
			Name:        "fetch_url",
			Description: "Download a web page (HTTP/HTTPS) and return its text. Only public internet addresses work; large pages are truncated.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","description":"Absolute URL"}},"required":["url"]}`),
		},
		{
			Name: "create_file",
			Description: "Create a downloadable file for the user. Markdown kinds: docx, pdf and md take Markdown (headings, paragraphs, bold/italic, lists, tables). " +
				"html takes one complete, self-contained HTML document (<!doctype html> with inline CSS and JS, no external files needed) and is saved as written; it can be previewed in the chat (Markdown is also accepted and converted). " +
				"pptx makes a 16:9 slide deck from Markdown: start each slide with a '# Title' line (or separate slides with a line of '---'; a first '## Heading' after '---' is the title), " +
				"then bullet or numbered lists, short paragraphs, bold/italic and Markdown tables; a line 'Notes:' starts the speaker notes of that slide; the first slide with only a title and a subtitle line becomes the title slide; " +
				"keep slides short (at most about 6 bullets each). " +
				"xlsx and csv take rows (a JSON array of arrays or objects, or CSV text, or a Markdown table; first row is the header). " +
				"Text kinds: txt (plain text), json (validated and pretty-printed), yaml (as written), xml (must be well-formed) and svg (a complete <svg> document, no scripts). " +
				"The file appears in the chat; do not paste its whole content again afterwards.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["docx","pptx","pdf","xlsx","md","csv","txt","html","json","yaml","xml","svg"]},` +
				`"filename":{"type":"string","description":"File name, for example report.docx or deck.pptx"},` +
				`"content":{"type":"string","description":"The content: Markdown (docx, pptx, pdf, md), a complete HTML document (html), rows (xlsx, csv) or the text itself (txt, json, yaml, xml, svg)"}},"required":["kind","filename","content"]}`),
		},
		{
			Name: "read_file",
			Description: "Read a file the user uploaded or that was generated earlier, by its id. Extracts text from: " + ReadableFormats + ". " +
				"Text-like files (json, yaml, xml, toml, ini, logs, source code) are returned as they are; pptx gives slide text and speaker notes; epub gives chapter text; zip gives an entry listing only. " +
				"Large files are truncated. Images cannot be read this way (the result says so).",
			Parameters: json.RawMessage(`{"type":"object","properties":{"file_id":{"type":"string"}},"required":["file_id"]}`),
		},
	}
}

// Known reports whether name is one of the tools.
func Known(name string) bool {
	switch name {
	case "web_search", "fetch_url", "create_file", "read_file":
		return true
	}
	return false
}

// Describe is a short human title for a call (shown as the step title).
func Describe(name string, args json.RawMessage) (title, detail string) {
	var a struct {
		Query    string `json:"query"`
		URL      string `json:"url"`
		Kind     string `json:"kind"`
		Filename string `json:"filename"`
		FileID   string `json:"file_id"`
	}
	_ = json.Unmarshal(args, &a)
	switch name {
	case "web_search":
		return "Searching the web", clipRunes(a.Query, 120)
	case "fetch_url":
		host := a.URL
		if u, err := url.Parse(a.URL); err == nil && u.Host != "" {
			host = u.Host
		}
		return "Reading " + clipRunes(host, 80), clipRunes(a.URL, 200)
	case "create_file":
		return "Creating " + clipRunes(files.SanitizeName(a.Filename), 80), a.Kind
	case "read_file":
		return "Reading a file", clipRunes(a.FileID, 80)
	case "list_servers", "run_on_server", "run_on_servers", "collect", "stop":
		return describeFleet(name, args)
	case "find_skills":
		return "Looking for skills", clipRunes(a.Query, 120)
	case "load_skill", "read_skill_file":
		var s struct {
			Name string `json:"name"`
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &s)
		if n := clipRunes(strings.TrimSpace(s.Name), 80); n != "" {
			return "Using skill: " + n, clipRunes(s.Path, 120)
		}
		return "Using a skill", ""
	}
	return name, ""
}

// Call runs one tool. A returned error is shown to the model as the tool
// result (it is meant to be readable and carries no secrets).
func (s *Set) Call(ctx context.Context, env Env, name string, args json.RawMessage) (Result, error) {
	switch name {
	case "web_search":
		var a struct {
			Query      string `json:"query"`
			MaxResults int    `json:"max_results"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return Result{}, errors.New("invalid arguments: expected {query, max_results}")
		}
		res, err := s.Search.Search(ctx, a.Query, a.MaxResults)
		if err != nil {
			return Result{}, err
		}
		if len(res) == 0 {
			return Result{Text: "No results."}, nil
		}
		var sb strings.Builder
		for i, r := range res {
			fmt.Fprintf(&sb, "%d. %s\n   %s\n   %s\n", i+1, r.Title, r.URL, r.Snippet)
		}
		return Result{Text: sb.String()}, nil

	case "fetch_url":
		var a struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.URL) == "" {
			return Result{}, errors.New("invalid arguments: expected {url}")
		}
		res, err := s.Fetch.Fetch(ctx, a.URL)
		if err != nil {
			return Result{}, err
		}
		text := res.Text
		trunc := res.Truncated
		if r := []rune(text); len(r) > maxFetchChars {
			text, trunc = string(r[:maxFetchChars]), true
		}
		out := "URL: " + res.URL + "\n\n" + text
		if trunc {
			out += "\n\n[truncated]"
		}
		return Result{Text: out}, nil

	case "create_file":
		var a struct {
			Kind     string          `json:"kind"`
			Filename string          `json:"filename"`
			Content  json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return Result{}, errors.New("invalid arguments: expected {kind, filename, content}")
		}
		content := ""
		if len(a.Content) > 0 {
			if json.Unmarshal(a.Content, &content) != nil {
				content = string(a.Content) // rows given as a JSON array
			}
		}
		if s.Files == nil {
			return Result{}, errors.New("file storage is not available")
		}
		r, err := RenderFile(a.Kind, a.Filename, content)
		if err != nil {
			return Result{}, err
		}
		f, err := s.Files.Put(ctx, files.File{UserID: env.UserID, Name: r.Name, Mime: r.Mime, TaskID: env.TaskID, ThreadID: env.ThreadID}, r.Data)
		switch {
		case errors.Is(err, files.ErrTooLarge):
			return Result{}, errors.New("the file is larger than the 20 MB limit")
		case errors.Is(err, files.ErrQuota):
			return Result{}, errors.New("the user's 500 MB file storage is full; ask them to delete files")
		case err != nil:
			return Result{}, errors.New("could not store the file")
		}
		return Result{Text: fmt.Sprintf("Created %s (file_id %s, %d bytes). It is attached to the chat for the user to download.", f.Name, f.ID, f.Size), File: &f}, nil

	case "read_file":
		var a struct {
			FileID string `json:"file_id"`
		}
		if err := json.Unmarshal(args, &a); err != nil || a.FileID == "" {
			return Result{}, errors.New("invalid arguments: expected {file_id}")
		}
		if s.Files == nil {
			return Result{}, errors.New("file storage is not available")
		}
		f, data, err := s.Files.Get(ctx, env.UserID, a.FileID)
		if errors.Is(err, files.ErrNotFound) {
			return Result{}, errors.New("no such file")
		}
		if err != nil {
			return Result{}, errors.New("could not load the file")
		}
		text, err := ExtractText(ctx, f.Name, f.Mime, data)
		if errors.Is(err, ErrIsImage) {
			return Result{}, fmt.Errorf("%s is an image (file_id %s): it has no text to extract and must be viewed with the image tools: %w", f.Name, f.ID, ErrIsImage)
		}
		if err != nil {
			return Result{}, err
		}
		trunc := false
		if r := []rune(text); len(r) > maxReadChars {
			text, trunc = string(r[:maxReadChars]), true
		}
		out := "File: " + f.Name + "\n\n" + text
		if trunc {
			out += "\n\n[truncated]"
		}
		return Result{Text: out}, nil
	}
	return Result{}, fmt.Errorf("unknown tool %q", name)
}
