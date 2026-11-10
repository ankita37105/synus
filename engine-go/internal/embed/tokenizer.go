package embed

import (
	"bufio"
	"fmt"
	"os"
	"unicode"
)

// wordPieceTokenizer is a BERT-style uncased WordPiece tokenizer, sufficient to
// feed all-MiniLM-L6-v2. It performs basic tokenization (lowercase, whitespace
// and punctuation splitting, CJK isolation) followed by greedy longest-match
// WordPiece against a vocab.txt loaded from disk.
type wordPieceTokenizer struct {
	vocab map[string]int64
	clsID int64
	sepID int64
	unkID int64
	padID int64
}

// loadWordPieceTokenizer reads a BERT-style vocab.txt (one token per line; the
// 0-based line number is the token id).
func loadWordPieceTokenizer(vocabPath string) (*wordPieceTokenizer, error) {
	f, err := os.Open(vocabPath)
	if err != nil {
		return nil, fmt.Errorf("open vocab %q: %w", vocabPath, err)
	}
	defer f.Close()

	vocab := make(map[string]int64, 30522)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var id int64
	for sc.Scan() {
		tok := sc.Text()
		// vocab.txt tokens never contain leading/trailing spaces; a trailing
		// \r from CRLF files must be stripped.
		if n := len(tok); n > 0 && tok[n-1] == '\r' {
			tok = tok[:n-1]
		}
		if _, exists := vocab[tok]; !exists {
			vocab[tok] = id
		}
		id++
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read vocab %q: %w", vocabPath, err)
	}
	if len(vocab) == 0 {
		return nil, fmt.Errorf("vocab %q is empty", vocabPath)
	}

	t := &wordPieceTokenizer{vocab: vocab}
	t.clsID = t.lookupSpecial("[CLS]", 101)
	t.sepID = t.lookupSpecial("[SEP]", 102)
	t.unkID = t.lookupSpecial("[UNK]", 100)
	t.padID = t.lookupSpecial("[PAD]", 0)
	return t, nil
}

func (t *wordPieceTokenizer) lookupSpecial(tok string, fallback int64) int64 {
	if id, ok := t.vocab[tok]; ok {
		return id
	}
	return fallback
}

// encode turns text into a sequence of token ids, framed by [CLS] ... [SEP] and
// truncated so the total length never exceeds maxSeq.
func (t *wordPieceTokenizer) encode(text string, maxSeq int) []int64 {
	if maxSeq < 2 {
		maxSeq = 2
	}
	ids := make([]int64, 0, maxSeq)
	ids = append(ids, t.clsID)
	limit := maxSeq - 1 // reserve one slot for the trailing [SEP]

	for _, word := range basicTokenize(text) {
		if len(ids) >= limit {
			break
		}
		for _, id := range t.tokenizeWord(word) {
			if len(ids) >= limit {
				break
			}
			ids = append(ids, id)
		}
	}
	ids = append(ids, t.sepID)
	return ids
}

// tokenizeWord applies greedy longest-match-first WordPiece to a single
// pre-tokenized word. An unmatchable word collapses to a single [UNK].
func (t *wordPieceTokenizer) tokenizeWord(word string) []int64 {
	runes := []rune(word)
	if len(runes) == 0 {
		return nil
	}
	if len(runes) > 100 { // matches BERT's max_input_chars_per_word
		return []int64{t.unkID}
	}

	ids := make([]int64, 0, 4)
	start := 0
	for start < len(runes) {
		end := len(runes)
		var matchID int64 = -1
		for end > start {
			sub := string(runes[start:end])
			if start > 0 {
				sub = "##" + sub
			}
			if id, ok := t.vocab[sub]; ok {
				matchID = id
				break
			}
			end--
		}
		if matchID < 0 {
			// Any unmatchable piece makes the whole word [UNK].
			return []int64{t.unkID}
		}
		ids = append(ids, matchID)
		start = end
	}
	return ids
}

// basicTokenize lowercases and splits text into tokens on whitespace and
// punctuation, isolating CJK characters, matching BERT's BasicTokenizer for an
// uncased model (minus accent stripping, which is immaterial for English).
func basicTokenize(text string) []string {
	var tokens []string
	cur := make([]rune, 0, 16)

	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, string(cur))
			cur = cur[:0]
		}
	}

	for _, r := range text {
		if r == 0 || r == 0xFFFD || isControl(r) {
			continue
		}
		if isWhitespace(r) {
			flush()
			continue
		}
		r = unicode.ToLower(r)
		if isPunct(r) || isCJK(r) {
			flush()
			tokens = append(tokens, string(r))
			continue
		}
		cur = append(cur, r)
	}
	flush()
	return tokens
}

func isWhitespace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r':
		return true
	}
	return unicode.IsSpace(r)
}

func isControl(r rune) bool {
	switch r {
	case '\t', '\n', '\r':
		return false
	}
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf)
}

// isPunct treats all ASCII non-alphanumeric printable characters as
// punctuation (as BERT does, e.g. '$', '^', '`') plus any Unicode punctuation.
func isPunct(r rune) bool {
	if (r >= 33 && r <= 47) || (r >= 58 && r <= 64) ||
		(r >= 91 && r <= 96) || (r >= 123 && r <= 126) {
		return true
	}
	return unicode.IsPunct(r)
}

// isCJK reports whether r is in a CJK ideograph block, which BERT splits into
// single-character tokens.
func isCJK(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF,
		r >= 0x3400 && r <= 0x4DBF,
		r >= 0x20000 && r <= 0x2A6DF,
		r >= 0x2A700 && r <= 0x2B73F,
		r >= 0x2B740 && r <= 0x2B81F,
		r >= 0x2B820 && r <= 0x2CEAF,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0x2F800 && r <= 0x2FA1F:
		return true
	}
	return false
}
