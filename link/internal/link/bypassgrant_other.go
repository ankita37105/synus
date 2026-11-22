//go:build !unix

package link

import "os"

// No group ownership on this platform (development only).
func chownPathGroup(string, int) error { return nil }

func chownFileGroup(*os.File, int) error { return nil }
