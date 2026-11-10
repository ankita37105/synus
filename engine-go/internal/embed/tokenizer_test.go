package embed

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBasicTokenize(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"lowercase and split", "Hello World", []string{"hello", "world"}},
		{"punctuation isolated", "hi,there!", []string{"hi", ",", "there", "!"}},
		{"ascii symbols are punct", "a$b^c`d", []string{"a", "$", "b", "^", "c", "`", "d"}},
		{"cjk isolated", "ab世界cd", []string{"ab", "世", "界", "cd"}},
		{"control dropped", "a\x00b\x01c", []string{"abc"}},
		{"replacement char dropped", "a�b", []string{"ab"}},
		{"tabs newlines whitespace", "a\tb\nc\r\nd", []string{"a", "b", "c", "d"}},
		{"unicode space", "a b", []string{"a", "b"}},
		{"unicode punct", "a—b", []string{"a", "—", "b"}},
		{"zero width format dropped", "a​b", []string{"ab"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := basicTokenize(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func writeVocab(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "vocab.txt")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const testVocab = "[PAD]\n[UNK]\n[CLS]\n[SEP]\nhello\nworld\nun\n##aff\n##able\n,\nplay\n##ing\n"

func TestLoadTokenizer(t *testing.T) {
	t.Run("ids from line numbers", func(t *testing.T) {
		tok, err := loadWordPieceTokenizer(writeVocab(t, testVocab))
		if err != nil {
			t.Fatal(err)
		}
		if tok.padID != 0 || tok.unkID != 1 || tok.clsID != 2 || tok.sepID != 3 {
			t.Fatalf("specials: %+v", tok)
		}
		if tok.vocab["hello"] != 4 {
			t.Fatalf("hello id %d", tok.vocab["hello"])
		}
	})
	t.Run("CRLF stripped", func(t *testing.T) {
		tok, err := loadWordPieceTokenizer(writeVocab(t, strings.ReplaceAll(testVocab, "\n", "\r\n")))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := tok.vocab["hello"]; !ok {
			t.Fatal("CR not stripped")
		}
	})
	t.Run("duplicate keeps first id", func(t *testing.T) {
		tok, err := loadWordPieceTokenizer(writeVocab(t, "a\nb\na\n"))
		if err != nil {
			t.Fatal(err)
		}
		if tok.vocab["a"] != 0 {
			t.Fatalf("a id %d", tok.vocab["a"])
		}
	})
	t.Run("special fallbacks when absent", func(t *testing.T) {
		tok, err := loadWordPieceTokenizer(writeVocab(t, "x\n"))
		if err != nil {
			t.Fatal(err)
		}
		if tok.clsID != 101 || tok.sepID != 102 || tok.unkID != 100 || tok.padID != 0 {
			t.Fatalf("%+v", tok)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		if _, err := loadWordPieceTokenizer(filepath.Join(t.TempDir(), "x")); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("empty vocab", func(t *testing.T) {
		if _, err := loadWordPieceTokenizer(writeVocab(t, "")); err == nil {
			t.Fatal("want error")
		}
	})
}

func TestEncode(t *testing.T) {
	tok, err := loadWordPieceTokenizer(writeVocab(t, testVocab))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		text   string
		maxSeq int
		want   []int64
	}{
		{"empty", "", 256, []int64{2, 3}},
		{"simple", "Hello, world", 256, []int64{2, 4, 9, 5, 3}},
		{"wordpiece split", "unaffable", 256, []int64{2, 6, 7, 8, 3}},
		{"playing", "playing", 256, []int64{2, 10, 11, 3}},
		{"unknown word", "zzz", 256, []int64{2, 1, 3}},
		{"partial match is whole UNK", "unzzz", 256, []int64{2, 1, 3}},
		{"truncate", "hello hello hello hello", 4, []int64{2, 4, 4, 3}},
		{"maxSeq below 2 clamps", "hello", 0, []int64{2, 3}},
		{"too-long word UNK", strings.Repeat("a", 101), 256, []int64{2, 1, 3}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tok.encode(tc.text, tc.maxSeq)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
	t.Run("never exceeds maxSeqLen", func(t *testing.T) {
		got := tok.encode(strings.Repeat("hello ", 1000), maxSeqLen)
		if len(got) != maxSeqLen || got[0] != 2 || got[len(got)-1] != 3 {
			t.Fatalf("len=%d", len(got))
		}
	})
}

func TestIsCJKAndPunct(t *testing.T) {
	for _, r := range []rune{'世', '㐀', '\U00020000', '豈'} {
		if !isCJK(r) {
			t.Errorf("%U should be CJK", r)
		}
	}
	for _, r := range []rune{'a', 'é', 'あ'} {
		if isCJK(r) {
			t.Errorf("%U should not be CJK", r)
		}
	}
	for _, r := range []rune{'!', '$', '`', '~', ':'} {
		if !isPunct(r) {
			t.Errorf("%q should be punct", r)
		}
	}
	if isPunct('a') || isPunct('5') {
		t.Error("alnum not punct")
	}
}
