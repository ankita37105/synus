//go:build linux

package vaultd

import "os"

type osProcFS struct{}

func (osProcFS) ReadFile(name string) ([]byte, error) { return os.ReadFile(name) }
func (osProcFS) Readlink(name string) (string, error) { return os.Readlink(name) }
func (osProcFS) ReadDir(name string) ([]string, error) {
	es, err := os.ReadDir(name)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Name()
	}
	return out, nil
}

func realCDPOwnerCheck(host string, port int, agentUID int, strict bool) (string, error) {
	return checkCDPOwner(osProcFS{}, host, port, agentUID, strict)
}
