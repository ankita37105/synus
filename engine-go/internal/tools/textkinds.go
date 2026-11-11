package tools

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// buildJSON validates JSON content and writes it indented.
func buildJSON(content string) ([]byte, error) {
	c := []byte(strings.TrimSpace(strings.TrimPrefix(content, "\ufeff")))
	var v any
	if err := json.Unmarshal(c, &v); err != nil {
		var se *json.SyntaxError
		if errors.As(err, &se) {
			line, col := lineCol(c, int(se.Offset))
			return nil, fmt.Errorf("invalid JSON at line %d, column %d: %v", line, col, err)
		}
		return nil, fmt.Errorf("invalid JSON: %v", err)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, c, "", "  "); err != nil {
		return nil, fmt.Errorf("invalid JSON: %v", err)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func lineCol(b []byte, off int) (int, int) {
	if off > len(b) {
		off = len(b)
	}
	line, col := 1, 1
	for _, c := range b[:off] {
		if c == '\n' {
			line, col = line+1, 1
		} else {
			col++
		}
	}
	return line, col
}

var reEventAttr = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)

// buildXML checks that content is well-formed XML with a single root element.
// For root "svg" it also requires an <svg> root, refuses scripting and adds
// the SVG namespace when it is missing.
func buildXML(content, root string) ([]byte, error) {
	c := strings.TrimSpace(strings.TrimPrefix(content, "\ufeff"))
	dec := xml.NewDecoder(strings.NewReader(c))
	dec.Strict = true
	depth, roots := 0, 0
	rootName := ""
	var rootNS string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			line, col := lineCol([]byte(c), int(dec.InputOffset()))
			return nil, fmt.Errorf("invalid XML near line %d, column %d: %v", line, col, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				rootName, rootNS = t.Name.Local, t.Name.Space
				if roots > 1 {
					return nil, errors.New("invalid XML: more than one root element")
				}
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
	if roots == 0 {
		return nil, errors.New("invalid XML: no root element")
	}
	if root == "svg" {
		if rootName != "svg" {
			return nil, errors.New("invalid SVG: the root element must be <svg>")
		}
		low := strings.ToLower(c)
		if strings.Contains(low, "<script") || strings.Contains(low, "javascript:") || reEventAttr.MatchString(c) || strings.Contains(low, "<foreignobject") {
			return nil, errors.New("SVG must not contain scripts, event handlers or foreignObject")
		}
		if rootNS == "" {
			i := strings.Index(c, "<svg")
			c = c[:i+4] + ` xmlns="http://www.w3.org/2000/svg"` + c[i+4:]
		}
	}
	return []byte(strings.ToValidUTF8(c, "\ufffd") + "\n"), nil
}
