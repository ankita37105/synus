//go:build !linux

package keyd

import "os"

const openNoFollow = 0

// readKeyFileSafe: no ownership/mode semantics off Linux (dev only); the
// caller has already rejected symlinks and non-regular files via Lstat.
func readKeyFileSafe(p string) ([]byte, error) { return os.ReadFile(p) }
