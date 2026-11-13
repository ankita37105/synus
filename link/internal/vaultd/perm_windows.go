//go:build windows

package vaultd

import (
	"fmt"
	"os"
)

func checkRootDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("%s must be a real directory", dir)
	}
	return nil
}

func checkKeyFile(string) error { return nil }
