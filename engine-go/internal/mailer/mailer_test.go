package mailer

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeSMTP is a tiny single-message SMTP server without STARTTLS.
type fakeSMTP struct {
	ln   net.Listener
	got  chan string
	auth chan string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, got: make(chan string, 1), auth: make(chan string, 1)}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		w := func(s string) { c.Write([]byte(s + "\r\n")) }
		w("220 fake ESMTP")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					inData = false
					f.got <- data.String()
					w("250 queued")
					continue
				}
				data.WriteString(line + "\n")
				continue
			}
			up := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(up, "EHLO"):
				c.Write([]byte("250-fake\r\n250 AUTH PLAIN\r\n"))
			case strings.HasPrefix(up, "AUTH PLAIN"):
				f.auth <- line
				w("235 ok")
			case strings.HasPrefix(up, "MAIL FROM"), strings.HasPrefix(up, "RCPT TO"):
				w("250 ok")
			case up == "DATA":
				inData = true
				w("354 go")
			case up == "QUIT":
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	return f
}

func TestDisabledWhenUnset(t *testing.T) {
	t.Setenv(EnvVar, "")
	m, err := FromEnv()
	if err != nil || m.Enabled() {
		t.Fatalf("want disabled, got %v %v", m, err)
	}
	if err := m.Send(context.Background(), "a@b.c", "s", "b"); err != ErrDisabled {
		t.Fatalf("got %v", err)
	}
}

func TestParseErrorsNeverLeakCredentials(t *testing.T) {
	for _, raw := range []string{"http://u:secretpw@h/", "smtp://u:secretpw@h:587", "smtp://u:secretpw@/?from=a@b.c", "smtp://u:secretpw@h:587?from=not-an-address"} {
		_, err := New(raw)
		if err == nil {
			t.Fatalf("%q should fail", raw)
		}
		if strings.Contains(err.Error(), "secretpw") {
			t.Fatalf("credential leaked: %v", err)
		}
	}
}

func TestSendDeliversMessage(t *testing.T) {
	f := newFakeSMTP(t)
	m, err := New("smtp://user:hunter2@" + f.ln.Addr().String() + "?from=Synus%20%3Cno-reply@example.com%3E")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Enabled() {
		t.Fatal("not enabled")
	}
	if err := m.Send(context.Background(), "bob@example.com", "Your code", "Code: 123456\nLine2"); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case msg := <-f.got:
		for _, want := range []string{"To: <bob@example.com>", "Subject: Your code", "From: \"Synus\" <no-reply@example.com>", "Code: 123456"} {
			if !strings.Contains(msg, want) {
				t.Errorf("message misses %q:\n%s", want, msg)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no message")
	}
	if a := <-f.auth; !strings.HasPrefix(a, "AUTH PLAIN") {
		t.Errorf("auth %q", a)
	}
}

func TestSendRejectsHeaderInjection(t *testing.T) {
	f := newFakeSMTP(t)
	m, _ := New("smtp://" + f.ln.Addr().String() + "?from=a@example.com")
	if err := m.Send(context.Background(), "bob@example.com", "hi\r\nBcc: evil@x.y", "b"); err == nil {
		t.Fatal("subject injection accepted")
	}
	if err := m.Send(context.Background(), "bob@example.com\r\nBcc: evil@x.y", "s", "b"); err == nil {
		t.Fatal("recipient injection accepted")
	}
}

func TestRefusesCredentialsInClearToRemoteHost(t *testing.T) {
	f := newFakeSMTP(t)
	m, _ := New("smtp://user:pw@mail.example.test:587?from=a@example.com")
	m.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return net.Dial("tcp", f.ln.Addr().String())
	}
	err := m.Send(context.Background(), "bob@example.com", "s", "b")
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("want STARTTLS refusal, got %v", err)
	}
	if strings.Contains(err.Error(), "pw") && strings.Contains(err.Error(), "user:") {
		t.Fatalf("leak: %v", err)
	}
}
