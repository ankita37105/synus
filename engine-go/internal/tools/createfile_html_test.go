package tools

import (
	"strings"
	"testing"
)

func TestRenderHTMLDocumentRaw(t *testing.T) {
	doc := "<!DOCTYPE html>\n<html><head><style>body{color:red}</style></head><body><h1>Jai Jagannath</h1><script>document.title='x'</script></body></html>"
	for name, in := range map[string]string{
		"plain":   doc,
		"fenced":  "```html\n" + doc + "\n```",
		"bare":    "```\n" + doc + "\n```",
		"spaces":  "\n\n  " + doc + "  \n",
		"bom":     "\ufeff" + doc,
		"partial": "<style>h1{color:red}</style>\n<h1>Hi</h1>",
	} {
		r, err := RenderFile("html", "site", in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := string(r.Data)
		if name == "partial" {
			if !strings.HasPrefix(got, "<style>h1{color:red}</style>") {
				t.Errorf("%s: not saved raw: %q", name, got)
			}
			continue
		}
		if got != doc+"\n" {
			t.Errorf("%s: got %q", name, got)
		}
	}
	// Invalid UTF-8 is repaired.
	r, err := RenderFile("html", "x", "<html><body>\xff</body></html>")
	if err != nil || !strings.Contains(string(r.Data), "\ufffd") {
		t.Errorf("utf8: %v %q", err, r.Data)
	}
}

func TestRenderHTMLMarkdownStillConverted(t *testing.T) {
	for _, in := range []string{
		"# Title\n\nSome <header> words and a <bodyguard>.",
		"```html\n# not really html\n```",                // fence stripped, then Markdown
		"Intro\n\n```html\n<body>x</body>\n```\n\nOutro", // a code sample inside Markdown
	} {
		r, err := RenderFile("html", "x", in)
		if err != nil {
			t.Fatal(err)
		}
		if s := string(r.Data); !strings.Contains(s, "<!DOCTYPE html>") && !strings.Contains(strings.ToLower(s), "<!doctype html>") {
			t.Errorf("%q not converted: %s", in, s)
		}
	}
}

func TestStripFenceOtherKinds(t *testing.T) {
	j, err := RenderFile("json", "a", "```json\n{\"a\":1}\n```")
	if err != nil || string(j.Data) != "{\n  \"a\": 1\n}\n" {
		t.Errorf("json: %v %q", err, j.Data)
	}
	y, err := RenderFile("yaml", "a", "```yml\na: 1\n```")
	if err != nil || string(y.Data) != "a: 1\n" {
		t.Errorf("yaml: %v %q", err, y.Data)
	}
	x, err := RenderFile("xml", "a", "```xml\n<a/>\n```")
	if err != nil || string(x.Data) != "<a/>\n" {
		t.Errorf("xml: %v %q", err, x.Data)
	}
	s, err := RenderFile("svg", "a", "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\"/>\n```")
	if err != nil || !strings.HasPrefix(string(s.Data), "<svg") {
		t.Errorf("svg: %v %q", err, s.Data)
	}
	// A fence with another language is left alone (and fails JSON validation).
	if _, err := RenderFile("json", "a", "```python\n{\"a\":1}\n```"); err == nil {
		t.Error("python fence must not be stripped for json")
	}
	// md and txt are never touched.
	m, _ := RenderFile("md", "a", "```html\n<b>x</b>\n```")
	if !strings.HasPrefix(string(m.Data), "```html") {
		t.Errorf("md changed: %q", m.Data)
	}
}
