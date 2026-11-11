// Package transcribe turns audio and video files into text using the user's
// own model key against an OpenAI-compatible POST {base}/audio/transcriptions
// endpoint (OpenAI, Groq or a custom compatible base URL). It is
// self-contained: it depends on nothing else in the hub.
package transcribe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
)

// MaxBytes is the per-request upload cap used by OpenAI and Groq.
const MaxBytes = 25 << 20

// Provider is a transcription endpoint plus the user's key. Name is "openai",
// "groq", or anything else (then BaseURL is required). Model optionally
// overrides the default model (no fallback happens for an explicit model).
type Provider struct {
	Name, BaseURL, APIKey string
	Model                 string
	// HTTPClient is optional; when nil a guarded client is used (no
	// redirects, no proxy, no connections to private addresses) and the base
	// URL is validated. An injected client is used as-is.
	HTTPClient *http.Client
}

// Result is a finished transcription.
type Result struct {
	Text     string
	Language string
	Duration float64 // seconds, 0 when the provider did not report it
}

// Errors callers may test with errors.Is.
var (
	ErrNoProvider  = errors.New("transcription needs an OpenAI or Groq key (or an OpenAI-compatible base URL)")
	ErrTooLarge    = errors.New("file is larger than the 25 MB transcription limit and this hub cannot split or compress audio; send a shorter or lower-bitrate recording")
	ErrFormat      = errors.New("unsupported audio/video format (supported: mp3, mp4, m4a, wav, webm, ogg, flac, mpeg)")
	ErrVideoAudio  = errors.New("can't read this video's audio: the provider rejected it; extract the audio track (mp3/m4a/wav) and send that instead")
	ErrEmptyResult = errors.New("the provider returned an empty transcript (no speech detected?)")
)

type spec struct {
	baseURL string
	model   string
	fallbk  string
}

var known = map[string]spec{
	"openai": {"https://api.openai.com/v1", "gpt-4o-mini-transcribe", "whisper-1"},
	"groq":   {"https://api.groq.com/openai/v1", "whisper-large-v3-turbo", ""},
}

// Supported reports whether the named provider (or an OpenAI-compatible
// custom endpoint) can transcribe.
func Supported(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai", "groq", "custom", "openai-compatible", "openai_compatible":
		return true
	}
	return false
}

var exts = map[string]string{
	"mp3": "audio/mpeg", "mpeg": "audio/mpeg", "mpga": "audio/mpeg", "m4a": "audio/mp4",
	"mp4": "audio/mp4", "wav": "audio/wav", "webm": "audio/webm", "ogg": "audio/ogg",
	"oga": "audio/ogg", "flac": "audio/flac",
}

var mimeExt = map[string]string{
	"audio/mpeg": "mp3", "audio/mp3": "mp3", "audio/mp4": "m4a", "audio/x-m4a": "m4a", "audio/m4a": "m4a",
	"audio/wav": "wav", "audio/x-wav": "wav", "audio/wave": "wav", "audio/webm": "webm",
	"audio/ogg": "ogg", "audio/flac": "flac", "audio/x-flac": "flac", "video/mp4": "mp4",
	"video/webm": "webm", "video/mpeg": "mpeg", "application/ogg": "ogg",
}

// detect picks the upload extension and whether the file is video.
func detect(name, mime string) (ext string, video bool, err error) {
	mt := strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	video = strings.HasPrefix(mt, "video/")
	ext = strings.TrimPrefix(strings.ToLower(path.Ext(strings.ReplaceAll(name, "\\", "/"))), ".")
	if _, ok := exts[ext]; ok {
		return ext, video, nil
	}
	if e, ok := mimeExt[mt]; ok {
		return e, video, nil
	}
	return "", video, ErrFormat
}

func baseOf(p Provider) (string, error) {
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		if k, ok := known[strings.ToLower(p.Name)]; ok {
			base = k.baseURL
		}
	}
	if base == "" {
		return "", ErrNoProvider
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("transcription base URL is invalid")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (allowPrivate() || p.HTTPClient != nil)) {
		return "", errors.New("transcription base URL must use https")
	}
	if p.HTTPClient == nil && !allowPrivate() {
		h := strings.ToLower(u.Hostname())
		if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".internal") {
			return "", errors.New("transcription base URL must not point at a private host")
		}
		if ip := net.ParseIP(h); ip != nil && privateIP(ip) {
			return "", errors.New("transcription base URL must not point at a private address")
		}
	}
	b := strings.TrimRight(u.String(), "/")
	if !strings.HasSuffix(u.Path, "/v1") && !strings.Contains(u.Path, "/v1/") {
		b += "/v1"
	}
	return b + "/audio/transcriptions", nil
}

// Transcribe uploads one audio/video file and returns its transcript.
func Transcribe(ctx context.Context, p Provider, name, mime string, data []byte) (Result, error) {
	redact := func(err error) error { return redactErr(err, p.APIKey) }
	if strings.TrimSpace(p.APIKey) == "" {
		return Result{}, ErrNoProvider
	}
	ext, video, err := detect(name, mime)
	if err != nil {
		return Result{}, err
	}
	if len(data) == 0 {
		return Result{}, errors.New("file is empty")
	}
	if len(data) > MaxBytes {
		return Result{}, ErrTooLarge
	}
	endpoint, err := baseOf(p)
	if err != nil {
		return Result{}, err
	}
	k := known[strings.ToLower(p.Name)]
	model, fallback := strings.TrimSpace(p.Model), ""
	if model == "" {
		model, fallback = k.model, k.fallbk
		if model == "" {
			model = "whisper-1"
		}
	}
	client := p.HTTPClient
	if client == nil {
		client = guardedClient()
	}
	up := "audio." + ext
	res, status, body, err := call(ctx, client, endpoint, p.APIKey, model, up, data)
	if err != nil {
		return Result{}, redact(err)
	}
	if fallback != "" && (status == 400 || status == 404) {
		res, status, body, err = call(ctx, client, endpoint, p.APIKey, fallback, up, data)
		if err != nil {
			return Result{}, redact(err)
		}
	}
	if status/100 != 2 {
		if video && (status == 400 || status == 415 || status == 422) {
			return Result{}, ErrVideoAudio
		}
		return Result{}, redact(fmt.Errorf("transcription failed: HTTP %d: %s", status, snippet(body)))
	}
	if strings.TrimSpace(res.Text) == "" {
		return Result{}, ErrEmptyResult
	}
	return res, nil
}

func call(ctx context.Context, c *http.Client, endpoint, key, model, filename string, data []byte) (Result, int, []byte, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	h.Set("Content-Type", "application/octet-stream")
	fw, _ := w.CreatePart(h)
	_, _ = fw.Write(data)
	_ = w.WriteField("model", model)
	if strings.HasPrefix(model, "gpt-4o") {
		_ = w.WriteField("response_format", "json")
	} else {
		_ = w.WriteField("response_format", "verbose_json")
	}
	_ = w.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return Result{}, 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := c.Do(req)
	if err != nil {
		return Result{}, 0, nil, fmt.Errorf("transcription request failed: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Result{}, 0, nil, fmt.Errorf("reading transcription response: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return Result{}, resp.StatusCode, b, nil
	}
	var out struct {
		Text     string  `json:"text"`
		Language string  `json:"language"`
		Duration float64 `json:"duration"`
		Usage    struct {
			Seconds float64 `json:"seconds"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return Result{}, resp.StatusCode, nil, errors.New("transcription response was not valid JSON")
	}
	d := out.Duration
	if d == 0 {
		d = out.Usage.Seconds
	}
	return Result{Text: strings.TrimSpace(out.Text), Language: out.Language, Duration: d}, resp.StatusCode, b, nil
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

type redacted struct{ msg string }

func (e redacted) Error() string { return e.msg }

// redactErr removes the key from an error message. The chain is deliberately
// dropped to avoid leaking it through Unwrap; context cancellation is kept.
func redactErr(err error, key string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if key = strings.TrimSpace(key); key != "" {
		msg = strings.ReplaceAll(msg, key, "[redacted]")
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: %w", msg, context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", msg, context.Canceled)
	}
	return redacted{msg}
}

// ---- SSRF-safe client (minimal copy of the hub's llm guard) ----

func allowPrivate() bool { return strings.TrimSpace(os.Getenv("SYNUS_ALLOW_PRIVATE_HOSTS")) == "1" }

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "::/96", "64:ff9b:1::/48",
		"100::/64", "2001::/32", "2001:10::/28", "2001:20::/28", "2001:db8::/32"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var (
	nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour   = netip.MustParsePrefix("2002::/16")
)

func privateIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || ip.Equal(net.IPv4bcast) {
		return true
	}
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	if a.Is6() {
		b := a.As16()
		var v4 net.IP
		switch {
		case nat64Prefix.Contains(a):
			v4 = net.IPv4(b[12], b[13], b[14], b[15])
		case sixToFour.Contains(a):
			v4 = net.IPv4(b[2], b[3], b[4], b[5])
		}
		if v4 != nil {
			return privateIP(v4)
		}
	}
	return false
}

func guardControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || privateIP(ip) {
		return errors.New("connection to a private address is not allowed")
	}
	return nil
}

var shared = map[bool]*http.Client{true: newClient(true), false: newClient(false)}

func guardedClient() *http.Client { return shared[!allowPrivate()] }

func newClient(guarded bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if guarded {
		d.Control = guardControl
	}
	tr := &http.Transport{
		DialContext:           d.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute, // transcribing 25 MB can be slow
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
