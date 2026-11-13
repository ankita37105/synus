// Command synus-vaultd is the per-server Private Vault daemon (docs/specs/PVAULT-NODE.md).
package main

import (
	"os"

	"github.com/synus/link/internal/vaultd"
)

func main() {
	os.Exit(vaultd.Main(os.Args[1:], os.Stdout, os.Stderr))
}
