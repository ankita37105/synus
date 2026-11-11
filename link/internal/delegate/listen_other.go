//go:build !unix

package delegate

import "errors"

// Listen is not supported on this platform (the node daemon only runs on Linux).
func Listen(ListenOptions) (*Listening, error) {
	return nil, errors.New("local delegation socket is not supported on this platform")
}

// Cleanup removes the socket file (no-op here).
func Cleanup(string) {}
