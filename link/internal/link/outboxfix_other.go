//go:build !unix

package link

import "os"

const openNoFollowFlag = 0

func fileGID(os.FileInfo) (uint32, bool) { return 0, false }
