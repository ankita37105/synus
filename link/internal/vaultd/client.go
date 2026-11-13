package vaultd

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

// SocketPath is the vault socket: $SYNUS_VAULT_SOCK or the installed default.
func SocketPath() string {
	if p := strings.TrimSpace(os.Getenv("SYNUS_VAULT_SOCK")); p != "" {
		return p
	}
	return DefaultSocket
}

// ConfigPath is the daemon config: $SYNUS_VAULTD_CONFIG or /etc/synus/vaultd.json.
func ConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("SYNUS_VAULTD_CONFIG")); p != "" {
		return p
	}
	return DefaultConfigPath
}

// Installed reports whether vaultd is installed on this host (its socket or config exists).
// Older installs have neither, and callers keep their previous behaviour.
func Installed() bool {
	if fi, err := os.Stat(SocketPath()); err == nil && fi.Mode()&os.ModeSocket != 0 {
		return true
	}
	_, err := os.Stat(ConfigPath())
	return err == nil
}

// Running reports whether the socket exists (the daemon is up or was up).
func Running() bool {
	fi, err := os.Stat(SocketPath())
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

// Client is a one-request-per-connection socket client.
type Client struct {
	Path    string
	Timeout time.Duration
	seq     uint64
}

// DefaultClient talks to SocketPath().
func DefaultClient() *Client { return &Client{Path: SocketPath()} }

// Do calls op and decodes the result into out (may be nil). A refusal from the daemon is
// returned as *Error.
func (c *Client) Do(ctx context.Context, op string, args any, out any) error {
	to := c.Timeout
	if to <= 0 {
		to = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Path)
	if err != nil {
		return &Error{Code: "vaultd_unavailable", Msg: "vault daemon is not reachable"}
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	c.seq++
	req, _ := json.Marshal(Request{V: 1, ID: itoa(int(c.seq)), Op: op, Args: raw})
	zero(raw)
	if len(req) > maxFrame {
		return &Error{Code: "too_large", Msg: "request is too large"}
	}
	buf := make([]byte, 4+len(req))
	binary.BigEndian.PutUint32(buf, uint32(len(req)))
	copy(buf[4:], req)
	zero(req)
	if _, err := conn.Write(buf); err != nil {
		zero(buf)
		return &Error{Code: "vaultd_unavailable", Msg: "vault daemon closed the connection"}
	}
	zero(buf)
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return &Error{Code: "vaultd_unavailable", Msg: "vault daemon closed the connection"}
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxFrame {
		return &Error{Code: "too_large", Msg: "response is too large"}
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(conn, body); err != nil {
		return &Error{Code: "vaultd_unavailable", Msg: "vault daemon closed the connection"}
	}
	var resp struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *RespErr        `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return errors.New("vault daemon sent an invalid response")
	}
	if !resp.OK {
		if resp.Error == nil {
			return &Error{Code: "internal", Msg: "vault daemon refused the request"}
		}
		return &Error{Code: resp.Error.Code, Msg: resp.Error.Message, Data: resp.Error.Data}
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}
