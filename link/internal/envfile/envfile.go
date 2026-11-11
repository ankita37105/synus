// Package envfile reads dotenv files and maintains a managed block of
// variables inside one without touching the rest of the file.
package envfile

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/synus/link/internal/fsutil"
)

const (
	beginMarker = "# >>> synus-link managed block (do not edit) >>>"
	endMarker   = "# <<< synus-link managed block <<<"
)

// Parse reads KEY=VALUE pairs from a dotenv file (all of it, managed block included).
// A missing file yields an empty map.
func Parse(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseLines(string(data)), nil
}

func parseLines(s string) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		k, v, ok := parseLine(sc.Text())
		if ok {
			out[k] = v
		}
	}
	return out
}

func parseLine(line string) (key, val string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
	k, v, found := strings.Cut(line, "=")
	if !found {
		return "", "", false
	}
	return strings.TrimSpace(k), unquote(strings.TrimSpace(v)), true
}

func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		inner := v[1 : len(v)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			if inner[i] == 0x5c && i+1 < len(inner) {
				i++
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return v[1 : len(v)-1]
	}
	return v
}

func quote(v string) string {
	safe := v != ""
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._~+/=:@-", r)) {
			safe = false
			break
		}
	}
	if safe {
		return v
	}
	v = strings.ReplaceAll(v, "\\", "\\\\")
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`
}

// ValidateValue rejects values that cannot be represented on one dotenv line.
func ValidateValue(v string) error {
	if strings.ContainsAny(v, "\r\n\x00") {
		return errors.New("value contains a newline or NUL byte")
	}
	return nil
}

// Managed returns the variables currently inside the managed block of path.
func Managed(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	_, block, _ := split(string(data))
	return parseLines(block), nil
}

// UpdateManaged applies mutate to the managed block's variables and rewrites the
// file atomically with mode 0600, leaving every line outside the block intact.
func UpdateManaged(path string, mutate func(vars map[string]string) error) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	rest, block, _ := split(string(data))
	vars := parseLines(block)
	if err := mutate(vars); err != nil {
		return err
	}
	for k, v := range vars {
		if err := ValidateValue(v); err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
	}
	return fsutil.WriteFileAtomic(path, []byte(render(rest, vars)), 0o600)
}

// split separates content into the text outside the block and the block body.
func split(s string) (rest, block string, found bool) {
	bi := strings.Index(s, beginMarker)
	if bi < 0 {
		return s, "", false
	}
	after := s[bi+len(beginMarker):]
	ei := strings.Index(after, endMarker)
	if ei < 0 {
		return s[:bi], after, true
	}
	tail := strings.TrimPrefix(after[ei+len(endMarker):], "\n")
	return s[:bi] + tail, after[:ei], true
}

func render(rest string, vars map[string]string) string {
	rest = strings.TrimRight(rest, "\n")
	var b strings.Builder
	if rest != "" {
		b.WriteString(rest)
		b.WriteString("\n")
	}
	if len(vars) == 0 {
		return b.String()
	}
	if rest != "" {
		b.WriteString("\n")
	}
	b.WriteString(beginMarker + "\n")
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString(k + "=" + quote(vars[k]) + "\n")
	}
	b.WriteString(endMarker + "\n")
	return b.String()
}
