package link

import "strings"

// The agent wraps risky tool output in <untrusted_tool_result ...> blocks and appends
// "[Tool loop warning: ...]" lines to tool results. Those belong to the model's context only; when a
// model or an OpenAI-compatible proxy echoes them into its reply they must not reach the chat.
const (
	echoBlockOpen  = "<untrusted_tool_result"
	echoBlockClose = "</untrusted_tool_result>"
)

var echoLineMarkers = []string{"[Tool loop warning", "[Tool loop hard stop"}

// echoScrubber strips echoed tool-result blocks from a stream of text chunks. Markers may be split
// across chunks, so a possible marker prefix at the end of a chunk is held back until the next one.
// The zero value is ready to use; callers serialise access.
type echoScrubber struct {
	buf  string
	mode int // 0 normal, 1 inside a block, 2 inside a loop-warning line
}

func (s *echoScrubber) feed(in string) string {
	s.buf += in
	var out strings.Builder
	for {
		switch s.mode {
		case 1:
			i := strings.Index(s.buf, echoBlockClose)
			if i < 0 {
				s.buf = tailKeep(s.buf, len(echoBlockClose)-1)
				return out.String()
			}
			s.buf = strings.TrimPrefix(s.buf[i+len(echoBlockClose):], "\n")
			s.mode = 0
		case 2:
			i := strings.IndexByte(s.buf, '\n')
			if i < 0 {
				s.buf = ""
				return out.String()
			}
			s.buf = s.buf[i+1:]
			s.mode = 0
		default:
			idx, mode, mlen := -1, 0, 0
			if i := strings.Index(s.buf, echoBlockOpen); i >= 0 {
				idx, mode, mlen = i, 1, len(echoBlockOpen)
			}
			for _, m := range echoLineMarkers {
				if i := strings.Index(s.buf, m); i >= 0 && (idx < 0 || i < idx) {
					idx, mode, mlen = i, 2, len(m)
				}
			}
			if idx >= 0 {
				out.WriteString(strings.TrimRight(s.buf[:idx], " \t"))
				s.buf = s.buf[idx+mlen:]
				s.mode = mode
				continue
			}
			hold := heldPrefixLen(s.buf)
			out.WriteString(s.buf[:len(s.buf)-hold])
			s.buf = s.buf[len(s.buf)-hold:]
			return out.String()
		}
	}
}

// flush returns held-back text at the end of the stream (an unfinished marker is dropped).
func (s *echoScrubber) flush() string {
	rest := ""
	if s.mode == 0 {
		rest = s.buf
	}
	s.buf, s.mode = "", 0
	return rest
}

func tailKeep(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// heldPrefixLen is the length of the longest suffix of s that is a proper prefix of a marker.
func heldPrefixLen(s string) int {
	best := 0
	for _, m := range append([]string{echoBlockOpen}, echoLineMarkers...) {
		for n := min(len(m)-1, len(s)); n > best; n-- {
			if strings.HasSuffix(s, m[:n]) {
				best = n
				break
			}
		}
	}
	return best
}

// scrubEchoedToolOutput cleans one complete text.
func scrubEchoedToolOutput(text string) string {
	if !strings.Contains(text, echoBlockOpen) && !strings.Contains(text, echoLineMarkers[0]) && !strings.Contains(text, echoLineMarkers[1]) {
		return text
	}
	var s echoScrubber
	return strings.TrimSpace(s.feed(text) + s.flush())
}
