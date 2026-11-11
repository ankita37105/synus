//go:build !linux

package sysinfo

// Sampler is a stub on non-Linux hosts (development only); it reports zeros.
type Sampler struct {
	Path string
}

// Sample returns an empty Resources value.
func (s *Sampler) Sample() Resources { return Resources{} }
