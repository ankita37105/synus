package connectortools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode"
)

// maxApprovalArgs is the most pretty-printed argument text an approval shows.
// Larger arguments of a tool without a dedicated summary are denied: the user
// must never approve something they could not see.
const maxApprovalArgs = 6000

// ErrArgsTooLong is returned by ApprovalPrompt when the arguments cannot be
// shown in full.
var ErrArgsTooLong = errors.New("the arguments are too large to show in an approval prompt, so the call was denied; use smaller arguments")

// CanonicalArgs validates tool arguments and returns them re-encoded in a
// canonical form (sorted keys, no duplicates). Duplicate object keys at any
// depth are rejected: decoders disagree on which one wins, so what the user
// sees could differ from what runs. Empty input means {}.
func CanonicalArgs(raw json.RawMessage) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`), nil
	}
	if raw[0] != '{' {
		return nil, errors.New("arguments must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := checkNoDupKeys(dec); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("arguments: unexpected data after the JSON object")
	}
	var v map[string]any
	d2 := json.NewDecoder(bytes.NewReader(raw))
	d2.UseNumber()
	if err := d2.Decode(&v); err != nil {
		return nil, fmt.Errorf("arguments: %v", err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSpace(buf.Bytes())), nil
}

func checkNoDupKeys(dec *json.Decoder) error {
	t, err := dec.Token()
	if err != nil {
		return fmt.Errorf("arguments: %v", err)
	}
	d, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return fmt.Errorf("arguments: %v", err)
			}
			k, _ := kt.(string)
			if seen[k] {
				return fmt.Errorf("arguments: duplicate key %q", clip(k, 40))
			}
			seen[k] = true
			if err := checkNoDupKeys(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token() // }
		return err
	case '[':
		for dec.More() {
			if err := checkNoDupKeys(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token() // ]
		return err
	}
	return nil
}

// ApprovalPrompt builds what the user is shown before a side-effect call.
// summary is a one-line human description; command is the multi-line detail
// (the tool name and its complete arguments). run is the canonical argument
// JSON that must be passed to tool.Run, so the call executes exactly what was
// shown. It returns ErrArgsTooLong when the arguments cannot be shown in full
// and the tool has no dedicated summary; callers must then deny.
func ApprovalPrompt(ctx context.Context, tool Tool, userID string, args json.RawMessage) (summary, command string, run json.RawMessage, err error) {
	run, err = CanonicalArgs(args)
	if err != nil {
		return "", "", nil, err
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, run, "", "  ") != nil {
		pretty.Reset()
		pretty.Write(run)
	}
	fits := pretty.Len() <= maxApprovalArgs
	if tool.Describe == nil {
		if !fits {
			return "", "", nil, ErrArgsTooLong
		}
		return "Allow the agent to use connector tool " + tool.Name + "?",
			tool.Name + "\n" + pretty.String(), run, nil
	}
	head := tool.Describe(ctx, userID, run)
	command = head
	if fits {
		command += "\n\nFull arguments:\n" + pretty.String()
	} else {
		command += fmt.Sprintf("\n\n(full arguments are %d bytes; the fields above are everything this tool uses, long text is shown clipped and marked)", pretty.Len())
	}
	return "Allow: " + oneLine(strings.SplitN(head, "\n", 2)[0]) + "?", command, run, nil
}

// field reads a string field of the canonical args.
func field(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// safeText makes agent-controlled text fit on one prompt line: control
// characters become spaces and anything past n bytes is cut with a marker that
// says how much was left out.
func safeText(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	c := clip(s, n)
	return strings.TrimSuffix(c, "...") + fmt.Sprintf("... [+%d more bytes]", len(s)-len(strings.TrimSuffix(c, "...")))
}

// describer returns the Describe func of a built-in tool (nil for read-only tools).
func (e *env) describer(connID, name string) func(ctx context.Context, userID string, args json.RawMessage) string {
	return func(ctx context.Context, userID string, args json.RawMessage) string {
		var m map[string]any
		_ = json.Unmarshal(args, &m)
		switch name {
		case "gmail_send":
			if id := field(m, "draft_id"); id != "" {
				return e.describeDraft(ctx, userID, connID, id)
			}
			return "Send email to " + safeText(field(m, "to"), 1000) + ccPart(m) + `, subject "` + safeText(field(m, "subject"), 200) + `"` +
				bodyPart(field(m, "body"))
		case "gmail_draft":
			return "Create a Gmail draft to " + safeText(field(m, "to"), 1000) + `, subject "` + safeText(field(m, "subject"), 200) + `"`
		case "calendar_create_event":
			return "Create calendar event \"" + safeText(field(m, "summary"), 200) + "\" " + safeText(field(m, "start"), 40) + " to " + safeText(field(m, "end"), 40) +
				calExtras(m)
		case "calendar_update_event":
			return "Update calendar event " + safeText(field(m, "event_id"), 100) + changed(m) + calExtras(m)
		case "drive_upload":
			return "Upload file \"" + safeText(field(m, "name"), 200) + "\" to Google Drive (" + fmt.Sprintf("%d bytes", len(field(m, "content"))) + ")" +
				bodyPartLabel("content", field(m, "content"))
		case "github_create_issue":
			return "Create GitHub issue in " + safeText(field(m, "repo"), 120) + `: "` + safeText(field(m, "title"), 200) + `"` + bodyPart(field(m, "body"))
		case "github_comment":
			return fmt.Sprintf("Comment on %s #%v", safeText(field(m, "repo"), 120), m["number"]) + bodyPart(field(m, "body"))
		}
		return "Use connector tool " + name
	}
}

func ccPart(m map[string]any) string {
	if cc := field(m, "cc"); cc != "" {
		return ", cc " + safeText(cc, 1000)
	}
	return ""
}

func bodyPart(b string) string { return bodyPartLabel("body", b) }

func bodyPartLabel(label, b string) string {
	if b == "" {
		return ""
	}
	return "\n" + label + " (" + fmt.Sprint(len(b)) + " bytes): " + safeText(b, 600)
}

func calExtras(m map[string]any) string {
	out := ""
	if at, ok := m["attendees"].([]any); ok && len(at) > 0 {
		var l []string
		for _, a := range at {
			if s, ok := a.(string); ok {
				l = append(l, safeText(s, 120))
			}
		}
		out += "\nattendees: " + strings.Join(l, ", ")
	}
	if c := field(m, "calendar_id"); c != "" {
		out += "\ncalendar: " + safeText(c, 120)
	}
	return out
}

func changed(m map[string]any) string {
	var l []string
	for _, k := range []string{"summary", "start", "end", "description", "location", "attendees", "time_zone"} {
		if _, ok := m[k]; ok {
			l = append(l, k)
		}
	}
	if len(l) == 0 {
		return ""
	}
	return " (changing " + strings.Join(l, ", ") + ")"
}

// describeDraft summarises sending an existing draft by reading its headers.
func (e *env) describeDraft(ctx context.Context, userID, connID, draftID string) string {
	head := "Send existing Gmail draft " + safeText(draftID, 100)
	id, err := pathID(draftID)
	if err != nil {
		return head + " (invalid draft id)"
	}
	q := url.Values{"format": {"metadata"}}
	for _, h := range []string{"To", "Cc", "Bcc", "Subject"} {
		q.Add("metadataHeaders", h)
	}
	b, _, err := e.apiCall(ctx, userID, connID, "GET", e.opt.GmailBase+"/users/me/drafts/"+id+"?"+q.Encode(), nil, nil, "gmail")
	if err != nil {
		return head + " (could not read the draft: recipients and subject unknown)"
	}
	var d struct {
		Message struct {
			Snippet string `json:"snippet"`
			Payload struct {
				Headers []struct{ Name, Value string } `json:"headers"`
			} `json:"payload"`
		} `json:"message"`
	}
	if json.Unmarshal(b, &d) != nil {
		return head + " (could not read the draft: recipients and subject unknown)"
	}
	hv := map[string]string{}
	for _, h := range d.Message.Payload.Headers {
		hv[strings.ToLower(h.Name)] = h.Value
	}
	out := "Send existing Gmail draft to " + safeText(hv["to"], 1000)
	if v := hv["cc"]; v != "" {
		out += ", cc " + safeText(v, 1000)
	}
	if v := hv["bcc"]; v != "" {
		out += ", bcc " + safeText(v, 1000)
	}
	out += `, subject "` + safeText(hv["subject"], 200) + `"`
	if sn := d.Message.Snippet; sn != "" {
		out += "\nstarts: " + safeText(sn, 300)
	}
	return out
}
