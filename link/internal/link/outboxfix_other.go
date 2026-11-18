//go:build !unix

package link

import "os"

const openReadFlags = 0

func ownedByCurrentUser(os.FileInfo) bool { return true }

func fileGID(os.FileInfo) (uint32, bool) { return 0, false }
