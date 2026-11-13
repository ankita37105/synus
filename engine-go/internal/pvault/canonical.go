// Package pvault holds the hub-side logic of the Private Vault that is not HTTP
// or storage: canonical JSON, the open-the-vault handshake state machine,
// roster and step-up verification, and input validation. The hub never
// decrypts anything here; it only verifies signatures made by keys the browser
// registered (PVAULT-CRYPTO.md, PVAULT-API.md).
package pvault

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// B64 is the only base64 flavour on the wire: URL-safe, no padding, strict
// (rejects "+", "/", "=" and non-canonical trailing bits).
var B64 = base64.RawURLEncoding.Strict()

// DecodeB64 decodes a strict URL-safe no-padding string.
func DecodeB64(s string) ([]byte, error) { return B64.DecodeString(s) }

// DecodeB64Len decodes and requires exactly n bytes.
func DecodeB64Len(s string, n int) ([]byte, error) {
	b, err := B64.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(b) != n {
		return nil, fmt.Errorf("want %d bytes, got %d", n, len(b))
	}
	return b, nil
}

// idPattern is the shape of client-generated ids: B64 of 16 random bytes.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// ValidID reports whether s is a well-formed client id.
func ValidID(s string) bool { return idPattern.MatchString(s) }

var intPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// Canonical encodes v (map[string]any, []any, string, bool, nil, json.Number
// or Go ints) as canonical JSON: keys sorted bytewise at every level, no
// whitespace, integers only, strings with RFC 8259 minimal escapes. This is
// byte-for-byte what JSON.stringify produces over a key-sorted structure.
func Canonical(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := canon(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// CanonicalizeJSON parses raw (duplicate keys collapse, last wins) and returns
// its canonical form. Callers compare the result to the original bytes to
// detect non-canonical input.
func CanonicalizeJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("trailing data")
	}
	return Canonical(v)
}

func canon(b *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		return canonString(b, x)
	case json.Number:
		if !intPattern.MatchString(string(x)) {
			return fmt.Errorf("non-integer number %q", string(x))
		}
		b.WriteString(string(x))
	case int:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(x, 10))
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := canon(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys) // bytewise on UTF-8
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := canonString(b, k); err != nil {
				return err
			}
			b.WriteByte(':')
			if err := canon(b, x[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("unsupported type %T", v)
	}
	return nil
}

func canonString(b *bytes.Buffer, s string) error {
	if !utf8.ValidString(s) {
		return errors.New("invalid UTF-8")
	}
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				b.WriteString(`\u00`)
				b.WriteString(strings.ToLower(fmt.Sprintf("%02x", r)))
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return nil
}
