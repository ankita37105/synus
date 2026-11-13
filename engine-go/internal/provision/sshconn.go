package provision

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// loginError is a classified failure to log in over the pinned connection.
type loginError struct {
	code string
	msg  string
	err  error
}

func (e *loginError) Error() string {
	if e.err != nil {
		return e.msg + ": " + sanitizeErr(e.err)
	}
	return e.msg
}

func (e *loginError) Unwrap() error { return e.err }

var (
	errHostKeyChanged = errors.New("the server's host key changed")
	errKbdRefused     = errors.New("keyboard-interactive prompt refused")
	// otpWords mark keyboard-interactive prompts that are not a plain password
	// (two-factor codes, tokens, ...). The hub never answers those.
	otpWords = regexp.MustCompile(`(?i)\b(verification|one[- ]?time|otp|token|passcode|pin|2fa|two[- ]?factor|authenticator|duo|yubikey|code)\b`)
)

// kbdState records why a keyboard-interactive login was refused.
type kbdState struct {
	mu     sync.Mutex
	reason string
}

func (k *kbdState) set(r string) {
	k.mu.Lock()
	if k.reason == "" {
		k.reason = r
	}
	k.mu.Unlock()
}

func (k *kbdState) get() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.reason
}

// kbdAnswerer answers a keyboard-interactive challenge with the password only
// when it is a single, hidden, password prompt. More than one question, an
// echoed question, or anything that looks like a two-factor code fails the
// login with a clear reason instead of sending the password to every prompt.
func kbdAnswerer(pw []byte, st *kbdState) ssh.KeyboardInteractiveChallenge {
	answered := 0
	return func(name, instruction string, qs []string, echos []bool) ([]string, error) {
		if len(qs) == 0 { // an informational round (banner/instructions)
			return nil, nil
		}
		if len(qs) > 1 {
			st.set("the server asks " + strconv.Itoa(len(qs)) + " questions at login (two-factor authentication?)")
			return nil, errKbdRefused
		}
		q := qs[0]
		all := name + " " + instruction + " " + q
		if (len(echos) > 0 && echos[0]) || otpWords.MatchString(all) || !strings.Contains(strings.ToLower(q), "password") {
			st.set("the server asks for something other than the password at login (" + boundPrompt(q) + "); two-factor logins are not supported")
			return nil, errKbdRefused
		}
		answered++
		if answered > 2 {
			return nil, errKbdRefused
		}
		return []string{string(pw)}, nil
	}
}

// boundPrompt makes a prompt safe and short for a user-facing message.
func boundPrompt(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > 60 {
		s = s[:60] + "..."
	}
	return strconv.Quote(s)
}

// dialPinned connects to the IP validated earlier and verifies the host key
// against the pinned fingerprint before any credential is sent.
func (p *Provisioner) dialPinned(ctx context.Context, pe *pending) (*ssh.Client, error) {
	var auth []ssh.AuthMethod
	if len(pe.creds.PrivateKey) > 0 {
		signer, err := parseSigner(pe.creds)
		if err != nil {
			return nil, &loginError{code: CodeBadCredentials, msg: "Could not read the private key", err: err}
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	kbd := &kbdState{}
	if len(pe.creds.Password) > 0 {
		// The ssh API needs strings; make them only at the moment of use (during
		// the handshake) instead of holding one for the whole job. The slice is
		// the credentials' own, so it is zeroed with them.
		pwb := pe.creds.Password
		auth = append(auth, ssh.PasswordCallback(func() (string, error) { return string(pwb), nil }),
			ssh.KeyboardInteractive(kbdAnswerer(pwb, kbd)))
	}
	keyChanged := false
	want := []byte(pe.hostKey.Fingerprint)
	addr := net.JoinHostPort(pe.ip.String(), strconv.Itoa(pe.target.Port))
	nc, err := p.dial(ctx, pe.ip, pe.target.Port)
	if err != nil {
		return nil, &loginError{code: CodeUnreachable, msg: "Could not reach the server", err: err}
	}
	_ = nc.SetDeadline(time.Now().Add(30 * time.Second))
	cfg := &ssh.ClientConfig{
		User: pe.target.Username,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if subtle.ConstantTimeCompare([]byte(fingerprintOf(key)), want) != 1 {
				keyChanged = true
				return errHostKeyChanged
			}
			return nil
		},
		ClientVersion: "SSH-2.0-SynusHub",
		Timeout:       p.cfg.DialTimeout,
	}
	c, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		switch {
		case keyChanged:
			return nil, &loginError{code: CodeHostKeyChanged,
				msg: "The server's SSH host key is not the one you confirmed (re-imaged server, or someone in between). Nothing was sent. Remove this server and add it again if the change is expected"}
		case kbd.get() != "":
			return nil, &loginError{code: CodeMFAUnsupported, msg: "Could not log in: " + kbd.get() + ". Use an SSH key, or the one-line install command"}
		case strings.Contains(err.Error(), "unable to authenticate"):
			return nil, &loginError{code: CodeAuthFailed, msg: "The server refused the login (wrong user name, password or key)"}
		}
		return nil, &loginError{code: CodeUnreachable, msg: "Could not log in to the server", err: err}
	}
	_ = nc.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

// keepAlive sends an OpenSSH keepalive request every interval until stop is
// closed. When missed requests in a row (no answer within the interval)
// reach 3, the connection is treated as dead and closed, which unblocks any
// running session with an error.
func keepAlive(c *ssh.Client, interval time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(interval)
	defer t.Stop()
	missed := 0
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		res := make(chan error, 1)
		go func() {
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			res <- err
		}()
		select {
		case <-stop:
			return
		case err := <-res:
			if err != nil {
				_ = c.Close()
				return
			}
			missed = 0
		case <-time.After(interval):
			missed++
			if missed >= 3 {
				_ = c.Close()
				return
			}
		}
	}
}

// runCmd executes cmd in a fresh session, feeding stdin and calling onLine for
// every line of stdout+stderr. It returns the exit status (-1 when it could not
// be determined).
func runCmd(ctx context.Context, c *ssh.Client, cmd string, stdin io.Reader, onLine func(string)) (int, error) {
	sess, err := c.NewSession()
	if err != nil {
		return -1, err
	}
	defer sess.Close()
	if stdin != nil {
		sess.Stdin = stdin
	}
	so, err := sess.StdoutPipe()
	if err != nil {
		return -1, err
	}
	se, err := sess.StderrPipe()
	if err != nil {
		return -1, err
	}
	if err := sess.Start(cmd); err != nil {
		return -1, err
	}
	var (
		lmu sync.Mutex
		wg  sync.WaitGroup
	)
	pump := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			lmu.Lock()
			onLine(sc.Text())
			lmu.Unlock()
		}
		_, _ = io.Copy(io.Discard, r)
	}
	wg.Add(2)
	go pump(so)
	go pump(se)

	done := make(chan error, 1)
	go func() {
		wg.Wait()
		done <- sess.Wait()
	}()
	select {
	case err := <-done:
		if err == nil {
			return 0, nil
		}
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			return ee.ExitStatus(), nil
		}
		return -1, err
	case <-ctx.Done():
		_ = sess.Close()
		_ = c.Close()
		return -1, ctx.Err()
	}
}
