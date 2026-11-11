package connectortools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"mime"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/synus/hub/internal/connectors"
)

const (
	maxDriveRead   = 1 << 20   // bytes of a Drive file fetched for reading
	maxUploadBytes = 5 << 20   // drive_upload content
	maxMailBody    = 256 << 10 // draft/send body
)

func hasService(scopes []string, svc string) bool {
	if len(scopes) == 0 {
		return true
	}
	for _, s := range scopes {
		if strings.Contains(strings.ToLower(s), svc) {
			return true
		}
	}
	return false
}

func (e *env) googleTools(c connectors.Connector) []Tool {
	id := c.ID
	var ts []Tool
	if hasService(c.Scopes, "gmail") || hasService(c.Scopes, "mail.google.com") {
		ts = append(ts,
			Tool{Name: "gmail_search", Description: "Search the user's Gmail. Uses Gmail search syntax (from:, subject:, newer_than:...). Returns message ids with sender, date, subject and snippet.",
				Params: schema(`{"query":{"type":"string","description":"Gmail search query"},"max_results":{"type":"integer","description":"1-20, default 10"}}`, "query"),
				Run:    e.audited(id, "gmail_search", e.gmailSearch(id))},
			Tool{Name: "gmail_read", Description: "Read one Gmail message (headers and plain-text body) by id.",
				Params: schema(`{"id":{"type":"string","description":"message id from gmail_search"}}`, "id"),
				Run:    e.audited(id, "gmail_read", e.gmailRead(id))},
			Tool{Name: "gmail_draft", Description: "Create a Gmail draft (not sent).",
				Params: schema(mailProps, "to", "subject", "body"),
				Run:    e.audited(id, "gmail_draft", e.gmailDraft(id)), SideEffect: true},
			Tool{Name: "gmail_send", Description: "Send an email from the user's Gmail, or send an existing draft by draft_id. Irreversible.",
				Params:     schema(withProp(mailProps, "draft_id", `{"type":"string","description":"send this existing draft instead of composing"}`)),
				Run:        e.audited(id, "gmail_send", e.gmailSend(id)),
				SideEffect: true},
		)
	}
	if hasService(c.Scopes, "calendar") {
		ts = append(ts,
			Tool{Name: "calendar_list", Description: "List calendar events in a time range (defaults: now to +7 days, primary calendar).",
				Params: schema(`{"time_min":{"type":"string","description":"RFC3339"},"time_max":{"type":"string","description":"RFC3339"},"calendar_id":{"type":"string"},"max_results":{"type":"integer","description":"1-50, default 20"}}`),
				Run:    e.audited(id, "calendar_list", e.calList(id))},
			Tool{Name: "calendar_create_event", Description: "Create a calendar event. start/end are RFC3339 date-times, or YYYY-MM-DD for all-day events.",
				Params:     schema(eventProps, "summary", "start", "end"),
				Run:        e.audited(id, "calendar_create_event", e.calCreate(id)),
				SideEffect: true},
			Tool{Name: "calendar_update_event", Description: "Update fields of an existing calendar event (only provided fields change).",
				Params:     schema(withProp(eventProps, "event_id", `{"type":"string"}`), "event_id"),
				Run:        e.audited(id, "calendar_update_event", e.calUpdate(id)),
				SideEffect: true},
		)
	}
	if hasService(c.Scopes, "drive") {
		ts = append(ts,
			Tool{Name: "drive_search", Description: "Full-text search of the user's Google Drive. Returns file ids, names, types and modified times.",
				Params: schema(`{"query":{"type":"string"},"max_results":{"type":"integer","description":"1-20, default 10"}}`, "query"),
				Run:    e.audited(id, "drive_search", e.driveSearch(id))},
			Tool{Name: "drive_read", Description: "Read a Drive file as text. Google Docs/Slides export as plain text, Sheets as CSV; text files are read directly; binary files are not readable.",
				Params: schema(`{"file_id":{"type":"string"}}`, "file_id"),
				Run:    e.audited(id, "drive_read", e.driveRead(id))},
			Tool{Name: "drive_upload", Description: "Upload a text file to Google Drive.",
				Params:     schema(`{"name":{"type":"string"},"content":{"type":"string"},"mime_type":{"type":"string","description":"default text/plain"},"folder_id":{"type":"string"}}`, "name", "content"),
				Run:        e.audited(id, "drive_upload", e.driveUpload(id)),
				SideEffect: true},
		)
	}
	return e.withDescribers(id, ts)
}

const mailProps = `{"to":{"type":"string","description":"comma-separated recipients"},"cc":{"type":"string"},"subject":{"type":"string"},"body":{"type":"string","description":"plain text"}}`

const eventProps = `{"summary":{"type":"string"},"start":{"type":"string"},"end":{"type":"string"},"description":{"type":"string"},"location":{"type":"string"},"attendees":{"type":"array","items":{"type":"string"},"description":"attendee emails"},"time_zone":{"type":"string","description":"IANA zone for date-times without offset"},"calendar_id":{"type":"string","description":"default primary"}}`

// schema builds an object JSON Schema from a full {"k":{...}} properties object.
func schema(props string, required ...string) json.RawMessage {
	if !json.Valid([]byte(props)) {
		panic("connectortools: bad schema fragment: " + props)
	}
	m := map[string]any{"type": "object", "properties": json.RawMessage(props)}
	if len(required) > 0 {
		m["required"] = required
	}
	b, _ := json.Marshal(m)
	return b
}

// withProp adds one property to a {..} properties object.
func withProp(base, key, val string) string {
	return strings.TrimSuffix(base, "}") + `,"` + key + `":` + val + "}"
}

// ---- Gmail ----

func (e *env) gmailSearch(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			Query string `json:"query"`
			Max   int    `json:"max_results"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Query) == "" {
			return "", errors.New("query is required")
		}
		q := url.Values{"q": {a.Query}, "maxResults": {fmt.Sprint(intArg(a.Max, 10, 20))}}
		b, _, err := e.apiCall(ctx, userID, conn, "GET", e.opt.GmailBase+"/users/me/messages?"+q.Encode(), nil, nil, "gmail")
		if err != nil {
			return "", err
		}
		var list struct {
			Messages []struct{ ID string } `json:"messages"`
		}
		if err := json.Unmarshal(b, &list); err != nil {
			return "", errors.New("gmail: unexpected response")
		}
		if len(list.Messages) == 0 {
			return "No messages found.", nil
		}
		var sb strings.Builder
		for _, m := range list.Messages {
			mq := url.Values{"format": {"metadata"}, "metadataHeaders": {"From", "Subject", "Date"}}
			mb, _, err := e.apiCall(ctx, userID, conn, "GET", e.opt.GmailBase+"/users/me/messages/"+url.PathEscape(m.ID)+"?"+mq.Encode(), nil, nil, "gmail")
			if err != nil {
				return "", err
			}
			var msg gmailMessage
			if json.Unmarshal(mb, &msg) != nil {
				continue
			}
			fmt.Fprintf(&sb, "id=%s | %s | From: %s | Subject: %s | %s\n", msg.ID, msg.header("Date"), clip(msg.header("From"), 120),
				clip(msg.header("Subject"), 160), clip(oneLine(html.UnescapeString(msg.Snippet)), 200))
		}
		return sb.String(), nil
	}
}

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Filename string `json:"filename"`
	Body     struct {
		Data string `json:"data"`
		Size int    `json:"size"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

type gmailMessage struct {
	ID      string `json:"id"`
	Snippet string `json:"snippet"`
	Payload struct {
		Headers []struct{ Name, Value string } `json:"headers"`
		gmailPart
	} `json:"payload"`
}

func (m gmailMessage) header(name string) string {
	for _, h := range m.Payload.Headers {
		if strings.EqualFold(h.Name, name) {
			return oneLine(h.Value)
		}
	}
	return ""
}

func decodeB64(s string) string {
	b, err := base64.URLEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			return ""
		}
	}
	return string(b)
}

var (
	reTags  = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>|<[^>]+>`)
	reBlank = regexp.MustCompile(`\n{3,}`)
)

// textOf finds the best text body: text/plain first, else stripped text/html.
func textOf(p gmailPart) (plain, htmlBody string, attachments []string) {
	if p.Filename != "" {
		attachments = append(attachments, p.Filename)
	} else if p.Body.Data != "" {
		switch {
		case strings.HasPrefix(p.MimeType, "text/plain"):
			plain = decodeB64(p.Body.Data)
		case strings.HasPrefix(p.MimeType, "text/html"):
			htmlBody = decodeB64(p.Body.Data)
		}
	}
	for _, c := range p.Parts {
		pp, hh, aa := textOf(c)
		if plain == "" {
			plain = pp
		}
		if htmlBody == "" {
			htmlBody = hh
		}
		attachments = append(attachments, aa...)
	}
	return
}

func (e *env) gmailRead(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if a.ID == "" {
			return "", errors.New("id is required")
		}
		mid, err := pathID(a.ID)
		if err != nil {
			return "", err
		}
		b, _, err := e.apiCall(ctx, userID, conn, "GET", e.opt.GmailBase+"/users/me/messages/"+mid+"?format=full", nil, nil, "gmail")
		if err != nil {
			return "", err
		}
		var msg gmailMessage
		if err := json.Unmarshal(b, &msg); err != nil {
			return "", errors.New("gmail: unexpected response")
		}
		plain, htm, atts := textOf(msg.Payload.gmailPart)
		body := plain
		if body == "" && htm != "" {
			body = html.UnescapeString(reTags.ReplaceAllString(htm, " "))
			body = reBlank.ReplaceAllString(strings.Join(strings.Fields(strings.ReplaceAll(body, "\r", "")), " "), "\n\n")
		}
		if body == "" {
			body = html.UnescapeString(msg.Snippet)
		}
		var sb strings.Builder
		for _, h := range []string{"From", "To", "Cc", "Date", "Subject"} {
			if v := msg.header(h); v != "" {
				fmt.Fprintf(&sb, "%s: %s\n", h, clip(v, 300))
			}
		}
		if len(atts) > 0 {
			fmt.Fprintf(&sb, "Attachments: %s\n", strings.Join(atts, ", "))
		}
		sb.WriteString("\n")
		sb.WriteString(strings.TrimSpace(body))
		return sb.String(), nil
	}
}

type mailArgs struct {
	To      string `json:"to"`
	Cc      string `json:"cc"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
	DraftID string `json:"draft_id"`
}

// hdrSafe rejects header injection.
func hdrSafe(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("line breaks are not allowed in address or subject fields")
	}
	return strings.TrimSpace(s), nil
}

// rawMessage builds the base64url RFC 5322 message Gmail expects.
func rawMessage(a mailArgs) (string, error) {
	to, err := hdrSafe(a.To)
	if err != nil {
		return "", err
	}
	cc, err := hdrSafe(a.Cc)
	if err != nil {
		return "", err
	}
	subj, err := hdrSafe(a.Subject)
	if err != nil {
		return "", err
	}
	if to == "" {
		return "", errors.New("to is required")
	}
	if len(a.Body) > maxMailBody {
		return "", errors.New("body is too long")
	}
	var b bytes.Buffer
	b.WriteString("To: " + to + "\r\n")
	if cc != "" {
		b.WriteString("Cc: " + cc + "\r\n")
	}
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", subj) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(a.Body))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return base64.URLEncoding.EncodeToString(b.Bytes()), nil
}

func (e *env) gmailDraft(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a mailArgs
		if err := decode(args, &a); err != nil {
			return "", err
		}
		raw, err := rawMessage(a)
		if err != nil {
			return "", err
		}
		b, _, err := e.apiCall(ctx, userID, conn, "POST", e.opt.GmailBase+"/users/me/drafts",
			map[string]string{"Content-Type": "application/json"}, jsonBody(map[string]any{"message": map[string]string{"raw": raw}}), "gmail")
		if err != nil {
			return "", err
		}
		var r struct{ ID string }
		_ = json.Unmarshal(b, &r)
		return "Draft created (id=" + r.ID + "). It was not sent.", nil
	}
}

func (e *env) gmailSend(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a mailArgs
		if err := decode(args, &a); err != nil {
			return "", err
		}
		var path string
		var body any
		if a.DraftID != "" {
			if _, err := pathID(a.DraftID); err != nil {
				return "", err
			}
			path, body = "/users/me/drafts/send", map[string]string{"id": a.DraftID}
		} else {
			raw, err := rawMessage(a)
			if err != nil {
				return "", err
			}
			path, body = "/users/me/messages/send", map[string]string{"raw": raw}
		}
		b, _, err := e.apiCall(ctx, userID, conn, "POST", e.opt.GmailBase+path,
			map[string]string{"Content-Type": "application/json"}, jsonBody(body), "gmail")
		if err != nil {
			return "", err
		}
		var r struct{ ID string }
		_ = json.Unmarshal(b, &r)
		return "Email sent (id=" + r.ID + ").", nil
	}
}

// ---- Calendar ----

func calID(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "primary", nil
	}
	return pathID(s)
}

// reProviderID is what Google ids look like (message, draft, event, file and
// calendar ids, which may be e-mail like).
var reProviderID = regexp.MustCompile(`^[A-Za-z0-9_.@#+=-]{1,256}$`)

// pathID validates an agent-supplied provider id and escapes it for a URL
// path. "." and ".." (dot segments) and anything with a slash are rejected so
// a call can never be redirected to a different resource.
func pathID(s string) (string, error) {
	if s == "." || s == ".." || !reProviderID.MatchString(s) {
		return "", errors.New("invalid id")
	}
	return url.PathEscape(s), nil
}

type calEvent struct {
	ID          string `json:"id"`
	Summary     string `json:"summary"`
	Location    string `json:"location"`
	Description string `json:"description"`
	Status      string `json:"status"`
	HTMLLink    string `json:"htmlLink"`
	Start       struct {
		DateTime string `json:"dateTime"`
		Date     string `json:"date"`
	} `json:"start"`
	End struct {
		DateTime string `json:"dateTime"`
		Date     string `json:"date"`
	} `json:"end"`
	Attendees []struct {
		Email string `json:"email"`
	} `json:"attendees"`
}

func (ev calEvent) line() string {
	s := ev.Start.DateTime
	if s == "" {
		s = ev.Start.Date
	}
	en := ev.End.DateTime
	if en == "" {
		en = ev.End.Date
	}
	out := fmt.Sprintf("id=%s | %s -> %s | %s", ev.ID, s, en, clip(oneLine(ev.Summary), 160))
	if ev.Location != "" {
		out += " | at " + clip(oneLine(ev.Location), 100)
	}
	if n := len(ev.Attendees); n > 0 {
		out += fmt.Sprintf(" | %d attendee(s)", n)
	}
	return out
}

func (e *env) calList(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			TimeMin    string `json:"time_min"`
			TimeMax    string `json:"time_max"`
			CalendarID string `json:"calendar_id"`
			Max        int    `json:"max_results"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		now := time.Now().UTC()
		if a.TimeMin == "" {
			a.TimeMin = now.Format(time.RFC3339)
		}
		if a.TimeMax == "" {
			a.TimeMax = now.Add(7 * 24 * time.Hour).Format(time.RFC3339)
		}
		q := url.Values{"timeMin": {a.TimeMin}, "timeMax": {a.TimeMax}, "singleEvents": {"true"},
			"orderBy": {"startTime"}, "maxResults": {fmt.Sprint(intArg(a.Max, 20, 50))}}
		cid, err := calID(a.CalendarID)
		if err != nil {
			return "", errors.New("invalid calendar_id")
		}
		b, _, err := e.apiCall(ctx, userID, conn, "GET", e.opt.CalendarBase+"/calendars/"+cid+"/events?"+q.Encode(), nil, nil, "calendar")
		if err != nil {
			return "", err
		}
		var r struct {
			Items []calEvent `json:"items"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return "", errors.New("calendar: unexpected response")
		}
		if len(r.Items) == 0 {
			return "No events in that range.", nil
		}
		var sb strings.Builder
		for _, ev := range r.Items {
			sb.WriteString(ev.line() + "\n")
		}
		return sb.String(), nil
	}
}

type eventArgs struct {
	EventID     string   `json:"event_id"`
	CalendarID  string   `json:"calendar_id"`
	Summary     *string  `json:"summary"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	Description *string  `json:"description"`
	Location    *string  `json:"location"`
	Attendees   []string `json:"attendees"`
	TimeZone    string   `json:"time_zone"`
}

var reDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func timeField(v, tz string) (map[string]string, error) {
	if reDate.MatchString(v) {
		return map[string]string{"date": v}, nil
	}
	if _, err := time.Parse(time.RFC3339, v); err != nil {
		if _, err2 := time.Parse("2006-01-02T15:04:05", v); err2 != nil || tz == "" {
			return nil, fmt.Errorf("invalid time %q: use RFC3339 or YYYY-MM-DD", v)
		}
	}
	m := map[string]string{"dateTime": v}
	if tz != "" {
		m["timeZone"] = tz
	}
	return m, nil
}

func (a eventArgs) body(requireTimes bool) (map[string]any, error) {
	m := map[string]any{}
	if a.Summary != nil {
		m["summary"] = *a.Summary
	}
	if a.Description != nil {
		m["description"] = *a.Description
	}
	if a.Location != nil {
		m["location"] = *a.Location
	}
	if a.Start != "" {
		f, err := timeField(a.Start, a.TimeZone)
		if err != nil {
			return nil, err
		}
		m["start"] = f
	} else if requireTimes {
		return nil, errors.New("start is required")
	}
	if a.End != "" {
		f, err := timeField(a.End, a.TimeZone)
		if err != nil {
			return nil, err
		}
		m["end"] = f
	} else if requireTimes {
		return nil, errors.New("end is required")
	}
	if len(a.Attendees) > 0 {
		var at []map[string]string
		for _, em := range a.Attendees {
			if strings.ContainsAny(em, " \r\n,") || !strings.Contains(em, "@") {
				return nil, fmt.Errorf("invalid attendee %q", em)
			}
			at = append(at, map[string]string{"email": em})
		}
		m["attendees"] = at
	}
	return m, nil
}

func (e *env) calCreate(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a eventArgs
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if a.Summary == nil || strings.TrimSpace(*a.Summary) == "" {
			return "", errors.New("summary is required")
		}
		body, err := a.body(true)
		if err != nil {
			return "", err
		}
		cid, err := calID(a.CalendarID)
		if err != nil {
			return "", errors.New("invalid calendar_id")
		}
		b, _, err := e.apiCall(ctx, userID, conn, "POST", e.opt.CalendarBase+"/calendars/"+cid+"/events",
			map[string]string{"Content-Type": "application/json"}, jsonBody(body), "calendar")
		if err != nil {
			return "", err
		}
		var ev calEvent
		_ = json.Unmarshal(b, &ev)
		return "Event created: " + ev.line(), nil
	}
}

func (e *env) calUpdate(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a eventArgs
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if a.EventID == "" {
			return "", errors.New("event_id is required")
		}
		body, err := a.body(false)
		if err != nil {
			return "", err
		}
		if len(body) == 0 {
			return "", errors.New("nothing to update")
		}
		cid, err := calID(a.CalendarID)
		if err != nil {
			return "", errors.New("invalid calendar_id")
		}
		eid, err := pathID(a.EventID)
		if err != nil {
			return "", errors.New("invalid event_id")
		}
		b, _, err := e.apiCall(ctx, userID, conn, "PATCH", e.opt.CalendarBase+"/calendars/"+cid+"/events/"+eid,
			map[string]string{"Content-Type": "application/json"}, jsonBody(body), "calendar")
		if err != nil {
			return "", err
		}
		var ev calEvent
		_ = json.Unmarshal(b, &ev)
		return "Event updated: " + ev.line(), nil
	}
}

// ---- Drive ----

type driveFile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mimeType"`
	ModifiedTime string `json:"modifiedTime"`
	Size         string `json:"size"`
}

func (e *env) driveSearch(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			Query string `json:"query"`
			Max   int    `json:"max_results"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Query) == "" {
			return "", errors.New("query is required")
		}
		esc := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(a.Query)
		q := url.Values{
			"q":        {"fullText contains '" + esc + "' and trashed = false"},
			"pageSize": {fmt.Sprint(intArg(a.Max, 10, 20))},
			"fields":   {"files(id,name,mimeType,modifiedTime,size)"},
			"orderBy":  {"modifiedTime desc"},
		}
		b, _, err := e.apiCall(ctx, userID, conn, "GET", e.opt.DriveBase+"/files?"+q.Encode(), nil, nil, "drive")
		if err != nil {
			return "", err
		}
		var r struct {
			Files []driveFile `json:"files"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return "", errors.New("drive: unexpected response")
		}
		if len(r.Files) == 0 {
			return "No files found.", nil
		}
		var sb strings.Builder
		for _, f := range r.Files {
			fmt.Fprintf(&sb, "id=%s | %s | %s | modified %s\n", f.ID, clip(oneLine(f.Name), 160), f.MimeType, f.ModifiedTime)
		}
		return sb.String(), nil
	}
}

func (e *env) driveRead(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			FileID string `json:"file_id"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if a.FileID == "" {
			return "", errors.New("file_id is required")
		}
		fid, err := pathID(a.FileID)
		if err != nil {
			return "", errors.New("invalid file_id")
		}
		mb, _, err := e.apiCall(ctx, userID, conn, "GET", e.opt.DriveBase+"/files/"+fid+"?fields=id,name,mimeType,size&supportsAllDrives=true", nil, nil, "drive")
		if err != nil {
			return "", err
		}
		var f driveFile
		if err := json.Unmarshal(mb, &f); err != nil {
			return "", errors.New("drive: unexpected response")
		}
		var u string
		switch {
		case f.MimeType == "application/vnd.google-apps.spreadsheet":
			u = e.opt.DriveBase + "/files/" + fid + "/export?mimeType=" + url.QueryEscape("text/csv")
		case strings.HasPrefix(f.MimeType, "application/vnd.google-apps."):
			if f.MimeType == "application/vnd.google-apps.folder" {
				return "", errors.New("this is a folder, not a file")
			}
			u = e.opt.DriveBase + "/files/" + fid + "/export?mimeType=" + url.QueryEscape("text/plain")
		case strings.HasPrefix(f.MimeType, "text/"), f.MimeType == "application/json", f.MimeType == "application/xml",
			f.MimeType == "application/x-yaml", f.MimeType == "application/javascript":
			u = e.opt.DriveBase + "/files/" + fid + "?alt=media&supportsAllDrives=true"
		default:
			return "", fmt.Errorf("%q (%s) is not a text file and cannot be read", f.Name, f.MimeType)
		}
		b, trunc, err := e.apiCall(ctx, userID, conn, "GET", u, nil, nil, "drive")
		if err != nil {
			return "", err
		}
		if len(b) > maxDriveRead {
			b, trunc = b[:maxDriveRead], true
		}
		out := "File: " + oneLine(f.Name) + " (" + f.MimeType + ")\n\n" + strings.ToValidUTF8(string(b), "")
		if trunc {
			out += "\n...[truncated]"
		}
		return out, nil
	}
}

func (e *env) driveUpload(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			Name     string `json:"name"`
			Content  string `json:"content"`
			MimeType string `json:"mime_type"`
			FolderID string `json:"folder_id"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Name) == "" {
			return "", errors.New("name is required")
		}
		if len(a.Content) > maxUploadBytes {
			return "", errors.New("content is too large (5 MB max)")
		}
		if a.MimeType == "" {
			a.MimeType = "text/plain"
		}
		if _, _, err := mime.ParseMediaType(a.MimeType); err != nil || strings.ContainsAny(a.MimeType, "\r\n") {
			return "", errors.New("invalid mime_type")
		}
		meta := map[string]any{"name": a.Name}
		if a.FolderID != "" {
			if _, err := pathID(a.FolderID); err != nil {
				return "", errors.New("invalid folder_id")
			}
			meta["parents"] = []string{a.FolderID}
		}
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		h := textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}}
		pw, _ := mw.CreatePart(h)
		_ = json.NewEncoder(pw).Encode(meta)
		pw, _ = mw.CreatePart(textproto.MIMEHeader{"Content-Type": {a.MimeType}})
		_, _ = pw.Write([]byte(a.Content))
		_ = mw.Close()
		b, _, err := e.apiCall(ctx, userID, conn, "POST", e.opt.DriveUpload+"/files?uploadType=multipart&fields=id,name,mimeType&supportsAllDrives=true",
			map[string]string{"Content-Type": "multipart/related; boundary=" + mw.Boundary()}, &buf, "drive")
		if err != nil {
			return "", err
		}
		var f driveFile
		_ = json.Unmarshal(b, &f)
		return fmt.Sprintf("Uploaded %q to Drive (id=%s).", f.Name, f.ID), nil
	}
}
