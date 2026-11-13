// Package mailer sends the hub's few transactional emails (verification and
// re-verification codes, vault alerts). It is configured by one optional
// environment variable:
//
//	SYNUS_SMTP_URL=smtp://user:pass@host:587?from=Synus%20%3Cno-reply@example.com%3E
//	SYNUS_SMTP_URL=smtps://user:pass@host:465?from=no-reply@example.com
//
// smtps uses implicit TLS; smtp upgrades with STARTTLS when the server offers
// it (and refuses to send credentials over a plaintext link to a non-loopback
// host). When the variable is unset the mailer is disabled (Enabled() false)
// and callers fall back to flows that do not need email. Credentials are never
// logged or put into error messages.
package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strings"
	"time"

	"github.com/synus/hub/internal/envcfg"
)

// EnvVar is the configuration variable.
const EnvVar = "SYNUS_SMTP_URL"

// ErrDisabled is returned by Send when no SMTP server is configured.
var ErrDisabled = errors.New("mailer: not configured")

// Mailer sends plain-text email.
type Mailer interface {
	// Enabled reports whether Send can work at all.
	Enabled() bool
	// Send delivers one plain-text message to a single recipient.
	Send(ctx context.Context, to, subject, body string) error
}

// Disabled is the zero mailer.
type Disabled struct{}

func (Disabled) Enabled() bool                                      { return false }
func (Disabled) Send(context.Context, string, string, string) error { return ErrDisabled }

// FromEnv builds the mailer from SYNUS_SMTP_URL. An unset variable yields
// Disabled; an invalid URL returns an error that never echoes the URL.
func FromEnv() (Mailer, error) {
	raw := strings.TrimSpace(envcfg.Get(EnvVar))
	if raw == "" {
		return Disabled{}, nil
	}
	return New(raw)
}

// SMTP is the net/smtp implementation.
type SMTP struct {
	host     string // host:port
	hostname string
	user     string
	pass     string
	implicit bool // smtps
	from     mail.Address
	timeout  time.Duration
	// tlsConfig is overridable in tests.
	tlsConfig *tls.Config
	// dial is overridable in tests.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// New parses an smtp:// or smtps:// URL.
func New(raw string) (*SMTP, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("mailer: SYNUS_SMTP_URL is not a valid URL")
	}
	m := &SMTP{timeout: 20 * time.Second}
	switch strings.ToLower(u.Scheme) {
	case "smtp":
	case "smtps":
		m.implicit = true
	default:
		return nil, errors.New("mailer: SYNUS_SMTP_URL must start with smtp:// or smtps://")
	}
	m.hostname = u.Hostname()
	if m.hostname == "" {
		return nil, errors.New("mailer: SYNUS_SMTP_URL has no host")
	}
	port := u.Port()
	if port == "" {
		if m.implicit {
			port = "465"
		} else {
			port = "587"
		}
	}
	m.host = net.JoinHostPort(m.hostname, port)
	if u.User != nil {
		m.user = u.User.Username()
		m.pass, _ = u.User.Password()
	}
	from := u.Query().Get("from")
	if from == "" {
		if strings.Contains(m.user, "@") {
			from = m.user
		} else {
			return nil, errors.New("mailer: SYNUS_SMTP_URL needs ?from=address")
		}
	}
	addr, err := mail.ParseAddress(from)
	if err != nil {
		return nil, errors.New("mailer: SYNUS_SMTP_URL has an invalid from address")
	}
	m.from = *addr
	m.dial = (&net.Dialer{Timeout: m.timeout}).DialContext
	return m, nil
}

// Enabled implements Mailer.
func (m *SMTP) Enabled() bool { return m != nil }

func hasCRLF(s string) bool { return strings.ContainsAny(s, "\r\n\x00") }

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Send implements Mailer.
func (m *SMTP) Send(ctx context.Context, to, subject, body string) error {
	if hasCRLF(subject) {
		return errors.New("mailer: invalid subject")
	}
	rcpt, err := mail.ParseAddress(to)
	if err != nil || hasCRLF(to) {
		return errors.New("mailer: invalid recipient")
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()

	conn, err := m.dial(ctx, "tcp", m.host)
	if err != nil {
		return fmt.Errorf("mailer: connect to %s failed", m.hostname)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	cfg := m.tlsConfig
	if cfg == nil {
		cfg = &tls.Config{ServerName: m.hostname, MinVersion: tls.VersionTLS12}
	}
	if m.implicit {
		conn = tls.Client(conn, cfg)
	}
	c, err := smtp.NewClient(conn, m.hostname)
	if err != nil {
		conn.Close()
		return errors.New("mailer: SMTP greeting failed")
	}
	defer c.Close()
	if !m.implicit {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(cfg); err != nil {
				return errors.New("mailer: STARTTLS failed")
			}
		} else if m.user != "" && !isLoopback(m.hostname) {
			return errors.New("mailer: server offers no STARTTLS; refusing to send credentials in clear")
		}
	}
	if m.user != "" {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(plainAuth{user: m.user, pass: m.pass}); err != nil {
				return errors.New("mailer: SMTP authentication failed")
			}
		}
	}
	if err := c.Mail(m.from.Address); err != nil {
		return errors.New("mailer: sender rejected")
	}
	if err := c.Rcpt(rcpt.Address); err != nil {
		return errors.New("mailer: recipient rejected")
	}
	w, err := c.Data()
	if err != nil {
		return errors.New("mailer: DATA failed")
	}
	msg := "From: " + m.from.String() + "\r\n" +
		"To: " + rcpt.String() + "\r\n" +
		"Subject: " + mimeHeader(subject) + "\r\n" +
		"Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n" +
		"Content-Transfer-Encoding: 8bit\r\n\r\n" +
		normalizeBody(body)
	if _, err := w.Write([]byte(msg)); err != nil {
		return errors.New("mailer: write failed")
	}
	if err := w.Close(); err != nil {
		return errors.New("mailer: message rejected")
	}
	return c.Quit()
}

// normalizeBody converts line endings to CRLF.
func normalizeBody(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n") + "\r\n"
}

func mimeHeader(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return mimeQ(s)
		}
	}
	return s
}

func mimeQ(s string) string {
	return "=?UTF-8?B?" + b64(s) + "?="
}

// plainAuth is PLAIN auth that works over any connection we already secured
// (net/smtp.PlainAuth refuses non-TLS even to loopback test servers).
type plainAuth struct{ user, pass string }

func (a plainAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.user + "\x00" + a.pass), nil
}

func (plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected server challenge")
	}
	return nil, nil
}
