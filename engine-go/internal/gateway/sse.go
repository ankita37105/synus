package gateway

import (
	"bufio"
	"io"
	"strings"
)

// sseEvent is one Server-Sent Events record: an optional event name and the
// concatenated data payload (SSE allows multiple data: lines per event).
type sseEvent struct {
	Name string
	Data string
}

// scanSSE reads an event stream from r and invokes fn for each complete event.
// It stops cleanly at EOF. Returning a non-nil error from fn aborts the scan
// and is propagated to the caller.
//
// A bufio.Reader (not Scanner) is used so single lines larger than 64 KiB — a
// real possibility for a fat delta chunk — don't truncate the stream.
func scanSSE(r io.Reader, fn func(sseEvent) error) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var ev sseEvent
	var data strings.Builder

	flush := func() error {
		if data.Len() == 0 && ev.Name == "" {
			return nil
		}
		ev.Data = data.String()
		out := ev
		ev = sseEvent{}
		data.Reset()
		return fn(out)
	}

	for {
		line, err := br.ReadString('\n')
		// Strip the trailing newline / carriage return.
		trimmed := strings.TrimRight(line, "\r\n")

		if trimmed == "" && line != "" {
			// Blank line terminates the current event.
			if ferr := flush(); ferr != nil {
				return ferr
			}
		} else if strings.HasPrefix(trimmed, ":") {
			// Comment / heartbeat line; ignore.
		} else if field, value, ok := splitField(trimmed); ok {
			switch field {
			case "event":
				ev.Name = value
			case "data":
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(value)
			}
		}

		if err != nil {
			if err == io.EOF {
				// Deliver any event that wasn't newline-terminated.
				return flush()
			}
			return err
		}
	}
}

// splitField parses an SSE "field: value" line. A single leading space after
// the colon is stripped, per the SSE spec.
func splitField(line string) (field, value string, ok bool) {
	i := strings.IndexByte(line, ':')
	if i < 0 {
		return "", "", false
	}
	field = line[:i]
	value = line[i+1:]
	value = strings.TrimPrefix(value, " ")
	return field, value, true
}
