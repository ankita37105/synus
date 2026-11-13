//go:build !unix

package delegate

import (
	"errors"
	"net"
	"os"
	"path/filepath"
)

// Listen serves the socket where the platform has unix sockets but no peer credentials (Windows 10+).
// The node daemon only runs on Linux; this exists so the local end-to-end harness can drive
// `synus-priv` and `synus-send-file`. The directory is created owner-only and there is no peer check,
// so it must not be used for a real deployment.
func Listen(o ListenOptions) (*Listening, error) {
	if o.Path == "" {
		return nil, errors.New("no socket path")
	}
	if err := os.MkdirAll(filepath.Dir(o.Path), 0o700); err != nil {
		return nil, err
	}
	_ = os.Remove(o.Path) // a stale socket from an earlier run
	ln, err := net.Listen("unix", o.Path)
	if err != nil {
		return nil, errors.New("local delegation socket is not supported on this platform: " + err.Error())
	}
	return &Listening{Listener: ln, Warning: "no peer check on this platform (development only)"}, nil
}

// Cleanup removes the socket file.
func Cleanup(path string) { _ = os.Remove(path) }
